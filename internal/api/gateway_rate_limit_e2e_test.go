package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/auth"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/delivery"
	"csgclaw/internal/config"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/im"
	"csgclaw/internal/llm"
	"csgclaw/internal/participant"
)

type mockGatewayResponse struct {
	status  int
	headers map[string]string
	body    string
}

func TestMockAIGateway429E2E(t *testing.T) {
	t.Cleanup(stubAuthStatus(func(*http.Request) (auth.Status, error) { return auth.Status{}, nil }))

	sseOK := mockGatewayResponse{
		status:  http.StatusOK,
		headers: map[string]string{"Content-Type": "text/event-stream"},
		body:    "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\"}\n\n",
	}

	scenarios := []struct {
		name              string
		responses         []mockGatewayResponse
		wantAttempts      int32
		wantTurnStatus    string
		wantSource        string
		wantCode          string
		wantErrorCode     string
		wantErrorContains string
		wantRetryAfter    int64
		wantRetryLimit    int64
		wantRetryOutcome  string
		wantFailureCode   string
	}{
		{
			name: "capacity_exceeded_concurrency_recovers",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"capacity_exceeded","message":"model capacity exceeded: concurrency_exceeded","param":"","type":"rate_limit_error"}}`},
				sseOK,
			},
			wantAttempts:     2,
			wantTurnStatus:   "succeeded",
			wantSource:       "gateway",
			wantCode:         "capacity_exceeded",
			wantRetryOutcome: "recovered",
		},
		{
			name: "capacity_exceeded_rpm_recovers",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"capacity_exceeded","message":"model capacity exceeded: rpm_exceeded","param":"","type":"rate_limit_error"}}`},
				sseOK,
			},
			wantAttempts:     2,
			wantTurnStatus:   "succeeded",
			wantSource:       "gateway",
			wantCode:         "capacity_exceeded",
			wantRetryOutcome: "recovered",
		},
		{
			name: "capacity_exceeded_tpm_recovers",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"capacity_exceeded","message":"model capacity exceeded: tpm_exceeded","param":"","type":"rate_limit_error"}}`},
				sseOK,
			},
			wantAttempts:     2,
			wantTurnStatus:   "succeeded",
			wantSource:       "gateway",
			wantCode:         "capacity_exceeded",
			wantRetryOutcome: "recovered",
		},
		{
			name: "capacity_exceeded_empty_reason_recovers",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"capacity_exceeded","message":"model capacity exceeded, please retry later","param":"","type":"rate_limit_error"}}`},
				sseOK,
			},
			wantAttempts:     2,
			wantTurnStatus:   "succeeded",
			wantSource:       "gateway",
			wantCode:         "capacity_exceeded",
			wantRetryOutcome: "recovered",
		},
		{
			name: "queue_full_then_token_plan_quota_exceeded",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"queue_full","message":"model capacity exceeded: queue_full","param":"","type":"rate_limit_error"}}`},
				{status: 429, body: `{"error":{"code":"token_plan_quota_exceeded","message":"token plan quota exceeded for model glm-5.1: used 120 of 100 tokens","param":"","type":"rate_limit_error"}}`},
			},
			wantAttempts:      2,
			wantTurnStatus:    "failed",
			wantSource:        "gateway",
			wantCode:          "token_plan_quota_exceeded",
			wantErrorCode:     "token_plan_quota_exceeded",
			wantErrorContains: "Token Plan 额度已用尽",
			wantRetryOutcome:  "failed",
			wantFailureCode:   "token_plan_quota_exceeded",
		},
		{
			name: "user_global_rpm_exceeded_parses_message_retry_after",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"user_g_rate_limit_exceeded","message":"user RPM rate limit exceeded on gateway global scope: please retry after 37 seconds","param":"","type":"rate_limit_error"}}`},
			},
			wantAttempts:      1,
			wantTurnStatus:    "failed",
			wantSource:        "gateway",
			wantCode:          "user_g_rate_limit_exceeded",
			wantErrorCode:     "user_g_rate_limit_exceeded",
			wantErrorContains: "全局请求速率超限",
			wantRetryAfter:    37,
			wantRetryLimit:    30,
		},
		{
			name: "user_model_tpm_exceeded_parses_message_retry_after",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"user_rate_limit_exceeded","message":"user TPM rate limit exceeded on model scope: please retry after 37 seconds","param":"","type":"rate_limit_error"}}`},
			},
			wantAttempts:      1,
			wantTurnStatus:    "failed",
			wantSource:        "gateway",
			wantCode:          "user_rate_limit_exceeded",
			wantErrorCode:     "user_rate_limit_exceeded",
			wantErrorContains: "当前模型请求速率超限",
			wantRetryAfter:    37,
			wantRetryLimit:    30,
		},
		{
			name: "token_plan_tokens_exhausted_no_retry",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"token_plan_quota_exceeded","message":"token plan quota exceeded for model glm-5.1: used 120 of 100 tokens","param":"","type":"rate_limit_error"}}`},
			},
			wantAttempts:      1,
			wantTurnStatus:    "failed",
			wantSource:        "gateway",
			wantCode:          "token_plan_quota_exceeded",
			wantErrorCode:     "token_plan_quota_exceeded",
			wantErrorContains: "Token Plan 额度已用尽",
		},
		{
			name: "token_plan_requests_exhausted_no_retry",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"code":"token_plan_quota_exceeded","message":"token plan quota exceeded for model glm-5.1: used 5 of 5 requests","param":"","type":"rate_limit_error"}}`},
			},
			wantAttempts:      1,
			wantTurnStatus:    "failed",
			wantSource:        "gateway",
			wantCode:          "token_plan_quota_exceeded",
			wantErrorCode:     "token_plan_quota_exceeded",
			wantErrorContains: "Token Plan 额度已用尽",
		},
		{
			name: "upstream_native_429_attributed_to_upstream",
			responses: []mockGatewayResponse{
				{status: 429, body: `{"error":{"message":"Rate limit reached for requests","type":"requests","param":null,"code":"rate_limit_exceeded"}}`},
				sseOK,
			},
			wantAttempts:     2,
			wantTurnStatus:   "succeeded",
			wantSource:       "upstream",
			wantCode:         "rate_limit_exceeded",
			wantRetryOutcome: "recovered",
		},
		{
			name: "empty_body_429_remains_unknown",
			responses: []mockGatewayResponse{
				{status: 429, body: `too many requests`},
				sseOK,
			},
			wantAttempts:     2,
			wantTurnStatus:   "succeeded",
			wantSource:       "unknown",
			wantCode:         "",
			wantRetryOutcome: "recovered",
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			var attempts atomic.Int32
			mockGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				idx := int(attempts.Add(1)) - 1
				if idx >= len(sc.responses) {
					idx = len(sc.responses) - 1
				}
				resp := sc.responses[idx]
				w.Header().Set("X-Request-ID", "gw-"+sc.name)
				for k, v := range resp.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(resp.status)
				_, _ = io.WriteString(w, resp.body)
			}))
			t.Cleanup(mockGateway.Close)

			controller := mustNewSeededServiceWithOptions(t, []agent.Agent{{
				ID: "agent-e2e", Name: "Gateway 验收", Role: agent.RoleWorker,
				RuntimeKind: agent.RuntimeKindCodex, RuntimeID: "rt-e2e", Status: "running", ProfileComplete: true,
			}})
			engine := agentengine.New(controller)
			participants := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
				ID: "pt-e2e", Channel: "csgclaw", Type: participant.TypeAgent, Name: "Gateway 验收",
				AgentID: "agent-e2e", ChannelUserRef: "user-e2e", ChannelUserKind: participant.ChannelUserKindLocalUserID,
				LifecycleStatus: participant.LifecycleStatusActive, Mentionable: true,
			}}), participant.WithAgentEngine(engine))
			bus := im.NewBus()
			statePath := filepath.Join(t.TempDir(), "im", "state.json")
			if err := im.SaveBootstrap(statePath, im.Bootstrap{
				CurrentUserID: "user-admin",
				Users: []im.User{
					{ID: "user-admin", Name: "验收用户", Role: "admin"},
					{ID: "user-e2e", Name: "Gateway 验收", Role: "worker"},
				},
				Rooms: []im.Room{{ID: "room-e2e", Title: "Mock Gateway E2E", Locale: "zh", Members: []string{"user-admin", "user-e2e"}}},
			}); err != nil {
				t.Fatal(err)
			}
			imService, err := im.NewServiceFromPathWithBus(statePath, bus)
			if err != nil {
				t.Fatal(err)
			}
			flushDiagnosticsOnCleanup(t, imService.Diagnostics())
			store, err := delivery.NewIMTranscriptStore(imService, participants, engine)
			if err != nil {
				t.Fatal(err)
			}
			renderer := delivery.NewTranscriptRenderer(store)
			handler := NewHandlerWithAuth(AgentServices{
				Records: controller, Workspace: controller.Workspace(), Models: controller.Models(), Runtime: controller,
			}, engine, imService, bus, nil, nil, nil, "", true)
			handler.SetParticipantService(participants)
			apiServer := httptest.NewServer(handler.Routes())
			t.Cleanup(apiServer.Close)

			turn := channel.TurnContext{
				AgentID: "agent-e2e", BindingID: "e2e", ParticipantID: "pt-e2e",
				RoomID: "room-e2e", ConversationKey: agentengine.ConversationKey(sc.name),
				TurnID: agentengine.TurnID(sc.name), SourceMessageID: "src-" + sc.name, Locale: "zh",
			}
			record := imService.Diagnostics().Begin(turn.RoomID, turn.SourceMessageID, "", turn.AgentID, string(turn.TurnID))
			record.Running()
			turnCtx := diagnostics.WithRecord(context.Background(), record)
			if err := renderer.Start(turnCtx, turn); err != nil {
				t.Fatal(err)
			}

			profile := agent.AgentProfile{
				Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG,
				BaseURL: mockGateway.URL + "/v1", ModelID: "glm-5.1", APIProtocol: "responses", ProfileComplete: true,
			}
			resp, reqErr := llm.NewService(config.ModelConfig{}, nil).Responses(llm.WithTaskProfile(turnCtx, profile), "agent-e2e", []byte(`{"input":"hello","stream":true}`))
			if resp != nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode >= 400 && reqErr == nil {
					reqErr = fmt.Errorf("gateway HTTP %d", resp.StatusCode)
				}
			}

			result := agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "ok"}
			if reqErr != nil {
				result = agentengine.TurnResult{
					Status: agentengine.TurnFailed,
					Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: reqErr.Error()},
				}
			}
			if err := renderer.Complete(turnCtx, turn, result); err != nil {
				t.Fatal(err)
			}

			if got := attempts.Load(); got != sc.wantAttempts {
				t.Fatalf("attempts = %d, want %d", got, sc.wantAttempts)
			}

			httpResp, err := http.Get(apiServer.URL + "/api/v1/messages?room_id=room-e2e")
			if err != nil {
				t.Fatal(err)
			}
			defer httpResp.Body.Close()
			if httpResp.StatusCode != http.StatusOK {
				t.Fatalf("GET messages status = %d", httpResp.StatusCode)
			}
			var messages []im.Message
			if err := json.NewDecoder(httpResp.Body).Decode(&messages); err != nil {
				t.Fatal(err)
			}
			if len(messages) == 0 {
				t.Fatalf("no messages persisted")
			}
			msg := messages[len(messages)-1]
			csgclawMeta, _ := msg.Metadata["csgclaw"].(map[string]any)
			rawProgress, err := json.Marshal(csgclawMeta["turn_progress"])
			if err != nil {
				t.Fatal(err)
			}
			var progress activity.TurnProgress
			if err := json.Unmarshal(rawProgress, &progress); err != nil {
				t.Fatal(err)
			}
			if progress.Status != sc.wantTurnStatus {
				t.Fatalf("progress.Status = %q, want %q", progress.Status, sc.wantTurnStatus)
			}

			if sc.wantTurnStatus == "failed" {
				if progress.ModelRequest == nil {
					t.Fatalf("expected model_request on failed turn")
				}
				if progress.ModelRequest.Source != sc.wantSource || progress.ModelRequest.Code != sc.wantCode || progress.ModelRequest.HTTPStatus != 429 {
					t.Fatalf("model_request = %+v, want source=%q code=%q status=429", progress.ModelRequest, sc.wantSource, sc.wantCode)
				}
				if progress.ModelRequest.RetryAfterSeconds != sc.wantRetryAfter || progress.ModelRequest.RetryWaitLimitSeconds != sc.wantRetryLimit {
					t.Fatalf("retry wait = (%d, %d), want (%d, %d)", progress.ModelRequest.RetryAfterSeconds, progress.ModelRequest.RetryWaitLimitSeconds, sc.wantRetryAfter, sc.wantRetryLimit)
				}
				if sc.wantErrorCode != "" && csgclawMeta["error_code"] != sc.wantErrorCode {
					t.Fatalf("metadata error_code = %v, want %q", csgclawMeta["error_code"], sc.wantErrorCode)
				}
				if sc.wantErrorContains != "" && !strings.Contains(progress.Error, sc.wantErrorContains) {
					t.Fatalf("progress.Error = %q, want substring %q", progress.Error, sc.wantErrorContains)
				}
			}

			if sc.wantRetryOutcome != "" {
				if len(progress.ModelRetries) != 1 {
					t.Fatalf("model_retries = %+v, want 1 entry", progress.ModelRetries)
				}
				retry := progress.ModelRetries[0]
				if retry.Outcome != sc.wantRetryOutcome {
					t.Fatalf("retry.Outcome = %q, want %q", retry.Outcome, sc.wantRetryOutcome)
				}
				if sc.wantFailureCode != "" {
					if retry.Failure == nil || retry.Failure.Code != sc.wantFailureCode || retry.Code != "queue_full" {
						t.Fatalf("retry = %+v, want retry.Code=queue_full failure.Code=%q", retry, sc.wantFailureCode)
					}
				} else if retry.Source != sc.wantSource || retry.Code != sc.wantCode {
					t.Fatalf("retry = %+v, want source=%q code=%q", retry, sc.wantSource, sc.wantCode)
				}
			}
		})
	}
}
