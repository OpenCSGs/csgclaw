package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/llm"
	runtimecodex "csgclaw/internal/runtime/codex"
)

func TestAgentSessionRateLimitSSE(t *testing.T) {
	for _, tc := range []struct {
		name, header, body, code string
		wait                     int
	}{
		{"capacity", "67", `{"error":{"code":"capacity_exceeded"}}`, "capacity_exceeded", 67},
		{"queue", "", `{"error":{"code":"queue_full","reset_seconds":70}}`, "queue_full", 70},
		{"global", "64", `{"error":{"code":"user_g_rate_limit_exceeded","message":"retry after 72 seconds","reset_seconds":67}}`, "user_g_rate_limit_exceeded", 72},
		{"model", "", `{"error":{"code":"user_rate_limit_exceeded","message":"retry after 68 seconds"}}`, "user_rate_limit_exceeded", 68},
		{"quota", "5", `{"error":{"code":"token_plan_quota_exceeded","reset_seconds":12}}`, "token_plan_quota_exceeded", 12},
		{"no wait", "", `{"error":{"code":"token_plan_quota_exceeded","reset_seconds":0}}`, "token_plan_quota_exceeded", 0},
		{"private code", "75", `{"error":{"code":"private-provider","message":"private-body"}}`, "rate_limit_exceeded", 75},
		{"stream alias", "", "event: error\ndata: " + `{"type":"error","error":{"code":"too_many_requests","reset_seconds":9}}` + "\n\n", "rate_limit_exceeded", 9},
		{"stream", "", "event: response.failed\ndata: " + `{"type":"response.failed","response":{"error":{"code":"upstream_rate_limit_exceeded","reset_seconds":8}}}` + "\n\n", "upstream_rate_limit_exceeded", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				if strings.HasPrefix(tc.body, "event:") {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer gateway.Close()
			profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG, BaseURL: gateway.URL + "/v1", ModelID: "glm-5.1", APIProtocol: "responses", ProfileComplete: true}
			var requestID string
			engine := &fakeSessionEngine{run: func(ctx context.Context, id string, req agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
				requestID = string(req.ID)
				svc := llm.NewService(config.ModelConfig{}, nil)
				resp, err := svc.Responses(llm.WithTaskProfile(ctx, profile), id, []byte(`{"input":"hello","stream":true}`))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if _, err := io.Copy(io.Discard, resp.Body); err != nil {
					t.Fatal(err)
				}
				return agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: "last status: 429 Too Many Requests private-body"}}
			}}
			h, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
			w := performAgentSessionRequest(t, h, "agent-alpha", "sse-limit", map[string]any{"input": "hello", "stream": true})
			body := w.Body.String()
			_, rest, ok := strings.Cut(body, "event: error\ndata: ")
			data, tail, _ := strings.Cut(rest, "\n\n")
			var event struct {
				Type  string
				Error map[string]any
			}
			if !ok || w.Code != http.StatusOK || json.Unmarshal([]byte(data), &event) != nil || event.Type != "error" ||
				!strings.HasPrefix(tail, "event: message_delta\n") || !strings.Contains(tail, `"stop_reason":"error"`) ||
				!strings.Contains(tail, "\n\nevent: message_stop\n") || strings.Contains(body, "private-") {
				t.Fatalf("unexpected SSE: %d %s", w.Code, body)
			}
			d := event.Error
			seconds, present := d["reset_seconds"]
			if d["type"] != "server_error" || d["message"] == "" || d["request_id"] != requestID || d["status"] != float64(429) || d["code"] != tc.code || present != (tc.wait > 0) || present && seconds != float64(tc.wait) {
				t.Fatalf("unexpected error: %s", data)
			}
		})
	}
}

func TestSessionRateLimitRequiresTerminalEvidence(t *testing.T) {
	status := diagnostics.ModelRequestStatus{State: "failed", Code: "queue_full", HTTPStatus: 429, RetryAfterSeconds: 67}
	if code, wait := sessionRateLimit(&agentengine.TurnError{Code: agentengine.ErrorCanceled}, status); code != "" || wait != 0 {
		t.Fatal("cancellation inherited a model error")
	}
	if code, wait := sessionRateLimit(&agentengine.TurnError{Code: "capacity_exceeded"}, status); code != "capacity_exceeded" || wait != 0 {
		t.Fatal("specific turn error inherited another code's wait")
	}
	for _, state := range []string{"recovered", "retrying"} {
		status.State = state
		if code, wait := sessionRateLimit(nil, status); code != "" || wait != 0 {
			t.Fatalf("unexpected hint for %s", state)
		}
	}
}

// Use a separate HTTP request and a live native turn, as in the Codex proxy.
func TestSessionRateLimitNativeTurn(t *testing.T) {
	rt := startRouteRuntime(t, "agent-route", nil)
	h := Handler{svc: roomScopeRuntimeRecords{runtime: rt}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	thread, err := rt.EnsureSession(ctx, "runtime", "room")
	if err != nil {
		t.Fatal(err)
	}
	var failure diagnostics.TurnFailure
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"code":"token_plan_quota_exceeded","reset_seconds":19}}`)
	}))
	defer gateway.Close()
	profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG, BaseURL: gateway.URL + "/v1", ModelID: "glm-5.1", APIProtocol: "responses", ProfileComplete: true}
	h.llm = llm.NewService(config.ModelConfig{}, nil)
	send := func(turn string) {
		req := httptest.NewRequestWithContext(llm.WithTaskProfile(t.Context(), profile), "POST", "/responses", strings.NewReader(`{"input":"hello","stream":true}`))
		req.Header.Set("X-Codex-Turn-Metadata", `{"thread_id":"thread","turn_id":"`+turn+`"}`)
		w := httptest.NewRecorder()
		h.handleBotLLMResponses(w, req, "agent-route")
		if w.Code != 429 {
			t.Errorf("proxy: %d %s", w.Code, w.Body.String())
		}
	}
	err = rt.PromptTurn(failure.WithContext(ctx), "runtime", runtimecodex.PromptRequest{
		SessionID: thread, Prompt: []runtimecodex.PromptContentBlock{runtimecodex.TextBlock("hello")},
		OnAccepted: func() {
			defer cancel()
			send("other")
			if failure.Latest().Code != "" {
				t.Error("wrong turn received failure")
			}
			send("turn")
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt cancellation: %v", err)
	}
	if got := failure.Latest(); got.Code != "token_plan_quota_exceeded" || got.RetryAfterSeconds != 19 {
		t.Fatalf("native failure: %+v", got)
	}
}
