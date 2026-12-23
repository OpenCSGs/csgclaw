package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/llm"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/codex"
)

func TestNativeGatewayStreamRecovery(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY")
	}
	t.Setenv("CSGCLAW_MODEL_IDLE_TIMEOUT", "500ms")
	record := diagnostics.New("").Begin("room", "source", "", "dev", "turn")
	var retries, recovered atomic.Int32
	record.ObserveModelRequest(func(s diagnostics.ModelRequestStatus) {
		if s.State == "retrying" {
			n := retries.Add(1)
			if n == 2 && (s.Code != "model_idle_timeout" || s.Source != "client") {
				t.Errorf("idle failure=%+v", s)
			}
			if s.MaxAttempts != 5 || s.Attempt < 1 || s.Attempt > 5 {
				t.Errorf("retry count=%+v", s)
			}
		}
		if s.State == "recovered" {
			recovered.Add(1)
		}
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "host"))

	var calls, tools atomic.Int64
	var interruptAll atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 4 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":"capacity_exceeded"}}`)
			return
		}
		if n >= 12 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(event map[string]any) {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		id := fmt.Sprintf("resp_%d", n)
		emit(map[string]any{"type": "response.created", "response": map[string]any{"id": id}})
		if interruptAll.Load() {
			return
		}
		switch n {
		case 2:
			emit(map[string]any{"type": "response.output_item.added", "item": map[string]any{"type": "message", "role": "assistant", "id": "msg_partial", "content": []any{}}})
			emit(map[string]any{"type": "response.output_text.delta", "item_id": "msg_partial", "output_index": 0, "content_index": 0, "delta": "Do"})
			return
		case 3: // Heartbeats alone cannot keep a stalled stream alive.
			for range 30 {
				fmt.Fprint(w, ": heartbeat\n\n")
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
			return
		case 1:
			emit(map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "function_call", "id": "tool_1", "call_id": "call_1", "name": "exec_command", "arguments": `{"cmd":"true"}`}})
		default:
			emit(map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "message", "role": "assistant", "id": "msg_done", "content": []any{map[string]any{"type": "output_text", "text": "Done."}}}})
		}
		emit(map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "status": "completed"}})
	}))
	defer upstream.Close()

	h := &Handler{
		llm: llm.NewService(config.ModelConfig{}, usageProfile{agent.AgentProfile{
			Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG, APIProtocol: "responses", ModelID: "fixture-model", BaseURL: upstream.URL + "/v1", APIKey: "fixture",
		}}),
		serverAccessToken: "fixture-token",
	}
	routes := h.Routes()
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes.ServeHTTP(w, r.WithContext(diagnostics.WithRecord(r.Context(), record)))
	}))
	defer bridge.Close()
	profile := agentruntime.Profile{
		Provider: "opencsg", BaseURL: bridge.URL + "/api/v1/agents/dev/llm", APIKey: "fixture-token", ModelID: "fixture-model",
	}
	rt := codex.New(codex.Dependencies{
		BinaryProvider: usageNativeBinary(binary), EventSink: codex.NewEventSink(),
		AgentHome: func(string) (string, error) { return filepath.Join(home, "agent"), nil },
		ResolveAgent: func(agentruntime.Handle) (codex.AgentRef, error) {
			return codex.AgentRef{ID: "dev", Name: "dev", Profile: profile, RuntimeOptions: map[string]any{"memory_mode": "disabled"}}, nil
		},
	})
	defer rt.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	handle, err := rt.New(ctx, agentruntime.Spec{RuntimeID: "rt-dev", AgentID: "dev", AgentName: "dev", Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	conversation := rt.Conversation(handle.RuntimeID)
	request := agentengine.TurnRequest{ID: "recover", ConversationKey: "recovery-test", Input: []agentengine.InputPart{{Kind: agentengine.InputPartText, Text: "Reply done."}}}
	sink := agentengine.EventSinkFunc(func(_ context.Context, event agentengine.TurnEvent) error {
		if event.Kind == agentengine.TurnEventToolCallStart {
			tools.Add(1)
		}
		return nil
	})
	result := conversation.Run(diagnostics.WithRecord(ctx, record), request, sink)
	if calls.Load() != 5 || result.Status != agentengine.TurnSucceeded || retries.Load() != 3 || recovered.Load() != 2 {
		t.Fatalf("calls=%d retries=%d recovered=%d status=%s error=%+v", calls.Load(), retries.Load(), recovered.Load(), result.Status, result.Error)
	}

	if result.Output != "Done." {
		t.Fatalf("unexpected recovered output: %q", result.Output)
	}
	if tools.Load() != 1 {
		t.Fatalf("tool starts=%d, expected exactly one", tools.Load())
	}
	interruptAll.Store(true)
	request.ID = "exhaust"
	result = conversation.Run(diagnostics.WithRecord(ctx, record), request, sink)
	if result.Status != agentengine.TurnFailed || calls.Load() != 11 || retries.Load() != 8 || tools.Load() != 1 {
		t.Fatalf("persistent failure: calls=%d retries=%d tools=%d status=%s", calls.Load(), retries.Load(), tools.Load(), result.Status)
	}

	request.ID = "pre-stream"
	result = conversation.Run(diagnostics.WithRecord(ctx, record), request, sink)
	if result.Status != agentengine.TurnFailed || calls.Load() != 12 || retries.Load() != 8 {
		t.Fatalf("pre-stream 502: calls=%d retries=%d status=%s", calls.Load(), retries.Load(), result.Status)
	}
}
