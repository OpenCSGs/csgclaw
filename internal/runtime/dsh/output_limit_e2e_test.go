package dsh

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/dshcli"
	"csgclaw/internal/modelcap"
	agentruntime "csgclaw/internal/runtime"
)

func TestOutputLimitNativeDSHE2E(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_DSH_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_DSH_BINARY to exercise native output limits")
	}
	for _, tc := range []struct {
		name, model   string
		advertised    int64
		contextWindow int64
		wantBudget    int
		partial       bool
		openCSG       bool
	}{
		{name: "QA Flash alias", model: "deepseek-v4.1-flash", wantBudget: 65536},
		{name: "official Flash alias", model: "deepseek-flash", wantBudget: 65536},
		{name: "1017 snapshot", model: "deepseek-v4.1-flash-1017", wantBudget: 65536},
		{name: "smaller deployment limit", model: "deepseek-v4.1-flash", advertised: 4096, wantBudget: 4096},
		{name: "unknown model", model: "custom-model", wantBudget: 8192},
		{name: "OpenCSG Auto default context", model: "auto", openCSG: true, wantBudget: 50_000},
		{name: "OpenCSG Auto smaller provider limit", model: "auto", openCSG: true, advertised: 8192, wantBudget: 8192},
		{name: "partial answer", model: "auto", openCSG: true, contextWindow: 262_144, wantBudget: 65_536, partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var limits []int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/messages" {
					http.NotFound(w, r)
					return
				}
				var body struct {
					Model     string `json:"model"`
					MaxTokens int    `json:"max_tokens"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if body.Model != tc.model {
					t.Errorf("model=%s want=%s", body.Model, tc.model)
				}
				mu.Lock()
				limits = append(limits, body.MaxTokens)
				mu.Unlock()
				text := ""
				if tc.partial {
					text = "Partial answer"
				}
				writeDSHMessageStream(w, body.Model, text, "max_tokens")
			}))
			defer server.Close()
			home := filepath.Join(t.TempDir(), "agent")
			profile := agentruntime.Profile{BaseURL: server.URL + "/v1", APIKey: "fixture-key", ModelID: tc.model, ReasoningEffort: "auto", OpenCSGGateway: tc.openCSG,
				ModelMetadata: modelcap.Resolve("api", server.URL, tc.model, modelcap.Metadata{ContextWindow: tc.contextWindow, MaxOutputTokens: tc.advertised}, modelcap.Metadata{}),
			}
			rt := New(Dependencies{
				ResolveBinary: func(context.Context) (dshcli.Info, error) {
					return dshcli.Info{Path: binary, Version: dshcli.DefaultVersion}, nil
				},
				ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
					return AgentRef{ID: "alice", RuntimeID: "rt-alice", Profile: profile}, nil
				},
				AgentHome: func(string) (string, error) { return home, nil },
			})
			defer rt.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := rt.Provision(ctx, agentruntime.ProvisionRequest{RuntimeID: "rt-alice", AgentID: "alice", Profile: profile}); err != nil {
				t.Fatal(err)
			}
			handle, err := rt.New(ctx, agentruntime.Spec{RuntimeID: "rt-alice", AgentID: "alice", Profile: profile})
			if err != nil {
				t.Fatal(err)
			}
			result := rt.Conversation(handle.RuntimeID).Run(ctx, contract.TurnRequest{
				ID: "turn", ConversationKey: "room:test", Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "Make a knowledge card."}},
			}, nil)
			if result.Status != contract.TurnFailed || contract.ErrorCodeOf(result.Error) != "output_token_limit" {
				t.Fatalf("missing output-limit failure: %+v", result)
			}
			if tc.partial && result.Output != "Partial answer" {
				t.Fatalf("partial answer was lost: %+v", result)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(limits) != 1 || limits[0] != tc.wantBudget {
				t.Fatalf("request limits=%v want one request with max_tokens=%d", limits, tc.wantBudget)
			}
		})
	}
}

// The managed DSH client uses the Messages wire format even when the
// configured gateway translates the request to Chat Completions.
func writeDSHMessageStream(w http.ResponseWriter, model, text, stop string) {
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(kind string, data map[string]any) {
		data["type"] = kind
		raw, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
	}
	emit("message_start", map[string]any{"message": map[string]any{
		"id": "fixture", "type": "message", "role": "assistant", "model": model, "content": []any{},
		"usage": map[string]int{"input_tokens": 100, "output_tokens": 0},
	}})
	block := func(index int, kind, value string) {
		emit("content_block_start", map[string]any{"index": index, "content_block": map[string]string{"type": kind, kind: ""}})
		emit("content_block_delta", map[string]any{"index": index, "delta": map[string]string{"type": kind + "_delta", kind: value}})
		emit("content_block_stop", map[string]any{"index": index})
	}
	index := 0
	if stop == "max_tokens" {
		block(index, "thinking", "Working on the task.")
		index++
	}
	if text != "" {
		block(index, "text", text)
	}
	emit("message_delta", map[string]any{"delta": map[string]string{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 10}})
	emit("message_stop", map[string]any{})
}
