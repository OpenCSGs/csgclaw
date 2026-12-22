package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/config"
	"csgclaw/internal/dshcli"
	"csgclaw/internal/llm"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/dsh"
)

// Exercise the real ACP process and HTTP bridge with a local streaming gateway.
// The first prompt reads a file, the next reuses its session, and the last starts a new one.
func TestNativeDSHAutoRoutingThroughBridge(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_DSH_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_DSH_BINARY")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	const sessionID = "ses_0123456789abcdef0123456789abcdef"
	const turnID = "turn_0123456789abcdef0123456789abcdef"
	var requests atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", 400)
			return
		}
		n := requests.Add(1)
		if body.Model != "auto" || r.Header.Get("CSG-Router-Auto-Profile") != "quality" {
			t.Errorf("request %d did not use Auto quality", n)
		}
		wantSession, wantTurn := "", ""
		if n == 2 || n == 3 {
			wantSession = sessionID
		}
		if n == 2 {
			wantTurn = turnID
			if len(body.Messages) == 0 {
				t.Error("missing tool messages")
				http.Error(w, "missing messages", 400)
				return
			}
			last := body.Messages[len(body.Messages)-1]
			if last.Role != "tool" || !strings.Contains(string(last.Content), "fixture-result") {
				t.Errorf("missing read result: %+v", last)
			}
		}
		if s, id := r.Header.Get("CSG-Router-Session-Id"), r.Header.Get("CSG-Router-Turn-Id"); s != wantSession || id != wantTurn {
			t.Errorf("request %d session=%q turn=%q, want %q %q", n, s, id, wantSession, wantTurn)
		}
		w.Header().Set("CSG-Router-Session-Id", sessionID)
		w.Header().Set("CSG-Router-Turn-Id", turnID)
		w.Header().Set("Content-Type", "text/event-stream")
		delta := map[string]any{"role": "assistant", "content": "done"}
		finish := "stop"
		if n == 1 {
			delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"index": 0, "id": "read-1", "type": "function", "function": map[string]string{"name": "read", "arguments": `{"file_path":"sample.txt"}`},
			}}}
			finish = "tool_calls"
		}
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": fmt.Sprintf("call-%d", n), "object": "chat.completion.chunk",
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}},
			})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		emit(delta, nil)
		emit(map[string]any{}, finish)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer gateway.Close()
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", gateway.URL+"/v1")
	upstream := agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "auto:quality", BaseURL: gateway.URL + "/v1", APIKey: "fixture"}
	h := &Handler{llm: llm.NewService(config.ModelConfig{}, usageProfile{upstream})}
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/messages":
			h.handleBotLLMMessages(w, r, "agent-dev")
		case "/v1/chat/completions":
			h.handleBotLLMChatCompletions(w, r, "agent-dev")
		default:
			http.NotFound(w, r)
		}
	}))
	defer bridge.Close()
	profile := agentruntime.Profile{ModelID: "auto:quality", BaseURL: bridge.URL + "/v1", APIKey: "local"}
	ref := dsh.AgentRef{ID: "agent-dev", RuntimeID: "rt-agent-dev", Profile: profile}
	rt := dsh.New(dsh.Dependencies{
		ResolveBinary: func(context.Context) (dshcli.Info, error) {
			return dshcli.Info{Path: binary, Version: dshcli.DefaultVersion}, nil
		},
		ResolveAgent: func(agentruntime.Handle) (dsh.AgentRef, error) { return ref, nil },
		AgentHome:    func(string) (string, error) { return home, nil },
	})
	defer rt.Close()
	h.svc = roomScopeRuntimeRecords{runtime: rt}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if err := rt.Provision(ctx, agentruntime.ProvisionRequest{AgentID: ref.ID, RuntimeID: ref.RuntimeID, Profile: profile}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rt.Layout(home).WorkspaceRoot, "sample.txt"), []byte("fixture-result"), 0600); err != nil {
		t.Fatal(err)
	}
	handle, err := rt.New(ctx, agentruntime.Spec{AgentID: ref.ID, RuntimeID: ref.RuntimeID, Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []contract.ConversationKey{"room-a", "room-a", "room-b"} {
		result := rt.Conversation(handle.RuntimeID).Run(ctx, contract.TurnRequest{
			ID: contract.TurnID(fmt.Sprint(i + 1)), ConversationKey: key, Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "Read sample.txt."}},
		}, nil)
		if result.Status != contract.TurnSucceeded || requests.Load() != int32(i+2) {
			t.Fatalf("turn %d: status=%v error=%v calls=%d", i+1, result.Status, result.Error, requests.Load())
		}
	}
}
