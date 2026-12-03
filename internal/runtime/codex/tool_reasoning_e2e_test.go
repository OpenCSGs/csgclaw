package codex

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

	"csgclaw/internal/agentengine/contract"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/taskconfig"
)

func TestNativeOpenCSGAutoSearchAcrossModelSwitchAndResume(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY to the bundled executable")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	type request struct {
		Model string
		Input json.RawMessage
		Tools []struct{ Type string }
	}
	requests := make(chan request, 10)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload request
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		requests <- payload
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"fixture\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"message\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture\",\"status\":\"completed\"}}\n\n")
	}))
	defer upstream.Close()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "host-codex"))
	t.Setenv("CSGCLAW_EXECUTION_MODE", "standard")
	profile := agentruntime.Profile{Provider: "csghub", OpenCSGGateway: true, ModelID: "fixture-model", BaseURL: upstream.URL + "/v1", APIKey: "fixture"}
	newRuntime := func() *Runtime {
		return New(Dependencies{
			BinaryProvider: fakeBinaryProvider{path: binary},
			EventSink:      NewEventSink(),
			AgentHome:      func(string) (string, error) { return filepath.Join(root, "agent"), nil },
			ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
				return AgentRef{ID: "agent", Name: "agent", Profile: profile, RuntimeOptions: map[string]any{"memory_mode": "disabled"}}, nil
			},
			ResolveRoomProfile: func(_, _ string, cfg taskconfig.Config) (agentruntime.Profile, error) {
				resolved := profile
				resolved.ModelID = cfg.ModelID
				return resolved, nil
			},
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	rt := newRuntime()
	defer func() { _ = rt.Close() }()
	const runtimeID = "rt-agent"
	if _, err := rt.New(ctx, agentruntime.Spec{RuntimeID: runtimeID, AgentID: "agent", AgentName: "agent", Profile: profile}); err != nil {
		t.Fatal(err)
	}
	var thread string
	run := func(id, model string, room, wantSearch bool) {
		t.Helper()
		req := contract.TurnRequest{ID: contract.TurnID(id), ConversationKey: "search-room", Input: []contract.InputPart{{Kind: contract.InputPartText, Text: id}}}
		if room {
			req.RoomConfiguration = &contract.RoomConfiguration{RoomID: "search-room", Configuration: taskconfig.Config{ModelID: model}}
		} else if model != profile.ModelID {
			req.Model = &contract.TurnModel{ModelID: model}
		}
		result := rt.Conversation(runtimeID).Run(ctx, req, nil)
		if result.Status != contract.TurnSucceeded {
			t.Fatalf("%s: %+v error=%+v", id, result, result.Error)
		}
		select {
		case got := <-requests:
			var hasSearch bool
			for _, tool := range got.Tools {
				hasSearch = hasSearch || tool.Type == "web_search" || tool.Type == "web_search_preview"
			}
			if got.Model != model || hasSearch != wantSearch {
				t.Errorf("%s: model = %q, web search = %t, want %q and %t", id, got.Model, hasSearch, model, wantSearch)
			}
			if thread != "" && !strings.Contains(string(got.Input), "first-turn-sentinel") {
				t.Errorf("%s: conversation history was lost", id)
			}
		default:
			t.Fatalf("%s: no model request", id)
		}
		meta, err := rt.readSessionMetadata(runtimeID)
		if err != nil {
			t.Fatal(err)
		}
		current := meta.ConversationSessions["search-room"]
		if current == "" || thread != "" && current != thread {
			t.Fatalf("%s: native thread = %q, previous = %q", id, current, thread)
		}
		thread = current
	}
	run("first-turn-sentinel", "auto", true, false)
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	rt = newRuntime()
	run("cold-resume", "auto", true, false)
	run("switch-to-fixed", profile.ModelID, true, true)
	run("switch-to-quality", "auto:quality", true, false)
	run("switch-back-to-fixed", profile.ModelID, true, true)
	run("override-to-auto", "auto", false, false)
	run("restore-default", profile.ModelID, false, true)
	run("override-to-economy", "auto:economy", false, false)
	run("restore-default-again", profile.ModelID, false, true)
}

func TestNativeSupportedReasoningAndSearchAcrossColdResume(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY to the bundled executable")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad JSON", 400)
			return
		}
		reasoning, _ := payload["reasoning"].(map[string]any)
		if reasoning["effort"] != "low" {
			t.Errorf("configured effort was changed: %v", reasoning)
		}
		sawSearch := false
		tools, _ := payload["tools"].([]any)
		for _, raw := range tools {
			tool, _ := raw.(map[string]any)
			if tool["type"] == "web_search" || tool["type"] == "web_search_preview" {
				sawSearch = true
			}
		}
		if !sawSearch {
			t.Error("supported native web search was disabled")
		}

		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(value any) { data, _ := json.Marshal(value); fmt.Fprintf(w, "data: %s\n\n", data) }
		emit(map[string]any{"type": "response.created", "response": map[string]any{"id": "response-minimal", "object": "response", "status": "in_progress"}})
		emit(map[string]any{"type": "response.output_item.done", "item": map[string]any{"id": "message-minimal", "type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "OK"}}}})
		emit(map[string]any{"type": "response.completed", "response": map[string]any{"id": "response-minimal", "object": "response", "status": "completed", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}})
	}))
	defer upstream.Close()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "host-codex"))
	profile := agentruntime.Profile{Provider: "codex", ModelID: "gpt-5.6-luna", ReasoningEffort: "low", BaseURL: upstream.URL + "/v1", APIKey: "fixture-only"}
	newRuntime := func() *Runtime {
		return New(Dependencies{BinaryProvider: fakeBinaryProvider{path: binary}, AgentHome: func(string) (string, error) { return filepath.Join(root, "agent-minimal"), nil }, ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "agent-minimal", Name: "minimal", RuntimeID: "rt-agent-minimal", Profile: profile, RuntimeOptions: map[string]any{"memory_mode": "disabled"}}, nil
		}})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	runtime := newRuntime()
	defer func() { runtime.Close() }()
	handle, err := runtime.New(ctx, agentruntime.Spec{RuntimeID: "rt-agent-minimal", AgentID: "agent-minimal", AgentName: "minimal", Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := runtime.EnsureEngineSession(ctx, handle.RuntimeID, "room:minimal")
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Prompt(ctx, handle.RuntimeID, thread, "Reply only OK."); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	runtime = newRuntime()
	resumed, err := runtime.EnsureEngineSession(ctx, handle.RuntimeID, "room:minimal")
	if err != nil || resumed != thread {
		t.Fatalf("cold resume: %q %v", resumed, err)
	}
	if err := runtime.Prompt(ctx, handle.RuntimeID, resumed, "Reply only OK again."); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 {
		t.Fatalf("successful native requests = %d", requests.Load())
	}
}
