package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/im"
	"csgclaw/internal/llm"
	agentruntime "csgclaw/internal/runtime"
	runtimecodex "csgclaw/internal/runtime/codex"
	"github.com/go-chi/chi/v5"
	"github.com/tiktoken-go/tokenizer"
)

// Count the serialized platform definitions on request one and all upstream
// JSON bytes tokenized with o200k_base across the turn, including discovery.
type platformStats struct{ first, tokens, total, requests int }

func TestPlatformDiscoveryNative(t *testing.T) {
	for _, tc := range []struct {
		label, name, prompt string
	}{
		{"qa", "", "What is two plus two?"},
		{"browser", "browser_list", "List the active browser sessions in this chat."},
		{"task", "room_task_create", "Create a participation task for this message."},
		{"base", "self_get", "Who are you?"},
		{"explicit_browser", "browser_list", "Call browser_list."},
		{"explicit_task", "room_task_create", "Call room_task_create."},
	} {
		t.Run(tc.label, func(t *testing.T) {
			full := measurePlatformTurn(t, tc.name, tc.prompt, false, "")
			compact := measurePlatformTurn(t, tc.name, tc.prompt, true, "")
			t.Logf("full=%+v compact=%+v", full, compact)
			if compact.first >= full.first || compact.tokens >= full.tokens || compact.total >= full.total || compact.requests != full.requests {
				t.Error("no savings")
			}
		})
	}
}

// A forced lookup repeats the fixed Codex context. Measure this cost
// separately from the direct path and bound it to one extra request.
func TestPlatformDiscoveryFallbackNative(t *testing.T) {
	for _, tc := range []struct{ name, prompt, query string }{
		{"browser_list", "List active web sessions.", "browser_list"},
		{"browser_list", "List active web sessions.", "browser"},
		{"browser_list", "List active web sessions.", "built-in browser sessions"},
		{"room_task_create", "Assign participation for this message.", "room_task_create"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			full := measurePlatformTurn(t, tc.name, tc.prompt, false, "")
			compact := measurePlatformTurn(t, tc.name, tc.prompt, true, tc.query)
			t.Logf("full=%+v compact=%+v", full, compact)
			if compact.requests != full.requests+1 || compact.total > full.total+full.total/full.requests {
				t.Fatal("excess discovery cost")
			}
		})
	}
}

func measurePlatformTurn(t *testing.T, name, prompt string, compact bool, query string) platformStats {
	var stats platformStats
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY to the bundled Codex binary")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	h := newAppTaskTestHandler(t)
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Room work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	source, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Ask dev to participate"})
	if err != nil {
		t.Fatal(err)
	}

	h.platformDiscovery = compact
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatal(err)
	}
	count := func(raw []byte) int {
		n, err := codec.Count(string(raw))
		if err != nil {
			t.Error(err)
		}
		return n
	}
	type call struct {
		name string
		args map[string]any
	}
	var calls []call
	add := func(n string, args map[string]any) { calls = append(calls, call{n, args}) }
	discover := query != ""
	if discover {
		add(discoverPlatform, map[string]any{"query": query})
	}
	switch name {
	case "browser_list":
		add(name, map[string]any{"room_id": room.ID})
	case "room_task_create":
		add(name, map[string]any{"room_id": room.ID, "source_message_id": source.ID, "title": "Participation"})
	case "self_get":
		add(name, map[string]any{})
	}
	var mu sync.Mutex
	var downgraded bool
	var prefix []json.RawMessage
	mux := chi.NewRouter()
	mux.HandleFunc("/api/v1/agents/{id}/mcp", func(w http.ResponseWriter, r *http.Request) {
		h.apps.Handler("agent-manager").ServeHTTP(w, r)
	})
	mux.HandleFunc("/v1/responses", func(w http.ResponseWriter, r *http.Request) { h.handleBotLLMResponses(w, r, "agent-manager") })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		stats.requests++
		n := stats.requests
		raw, err := io.ReadAll(r.Body)
		if err != nil || n > len(calls)+1 {
			t.Error("unexpected upstream request", n, err)
			http.Error(w, "bad request", 400)
			return
		}
		var wire struct {
			Tools []struct {
				Name  string
				Tools []json.RawMessage
			}
			Input []struct {
				Type   string
				Output json.RawMessage
			}
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			t.Error(err)
		}
		stats.total += count(raw)
		found := false
		workerTool := false
		for _, ns := range wire.Tools {
			if ns.Name != "mcp__csgclaw" {
				continue
			}
			if compact && !downgraded {
				if len(ns.Tools) < len(prefix) {
					t.Error("lost definitions")
				} else {
					for i, def := range prefix {
						if string(def) != string(ns.Tools[i]) {
							t.Error("unstable definition order")
							break
						}
					}
				}
				prefix = ns.Tools
			}
			if n == 1 {
				stats.first = len(ns.Tools)
				defs, _ := json.Marshal(ns.Tools)
				stats.tokens = count(defs)
			}
			for _, def := range ns.Tools {
				var fn struct{ Name string }
				json.Unmarshal(def, &fn)
				if downgraded && managerOperation(fn.Name) {
					t.Errorf("revoked tool %s", fn.Name)
				}
				if fn.Name == "skill_ensure_enabled" {
					workerTool = true
				}
				if n == 1 && compact && platformGroup(fn.Name) != "base" && (discover || platformGroup(fn.Name) != platformGroup(name)) {
					t.Errorf("unexpected %s", fn.Name)
				}
				if n <= len(calls) && fn.Name == calls[n-1].name {
					found = true
				}
			}
		}
		if downgraded && !workerTool {
			t.Error("worker catalog not reloaded")
		}
		if n <= len(calls) && !found {
			t.Errorf("missing %s", calls[n-1].name)
		}
		if n > 1 && len(wire.Input) == 0 {
			t.Error("missing result")
			http.Error(w, "bad request", 400)
			return
		}
		if n > 1 {
			last := wire.Input[len(wire.Input)-1]
			want := map[string]string{discoverPlatform: name, "browser_list": "[]", "room_task_create": "Participation", "self_get": "agent-manager"}[calls[n-2].name]
			if last.Type != "function_call_output" || !strings.Contains(string(last.Output), want) {
				t.Errorf("missing %s result: %.180s", want, last.Output)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(value any) { raw, _ := json.Marshal(value); fmt.Fprintf(w, "data: %s\n\n", raw) }
		emit(map[string]any{"type": "response.created", "response": map[string]any{"id": fmt.Sprintf("response-%d", n)}})
		if n <= len(calls) {
			call := calls[n-1]
			args, _ := json.Marshal(call.args)
			emit(map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "function_call", "call_id": fmt.Sprintf("call-%d", n), "namespace": "mcp__csgclaw", "name": call.name, "arguments": string(args)}})
		} else {
			emit(map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "message", "role": "assistant", "id": "done", "content": []map[string]any{{"type": "output_text", "text": "Dispatched"}}}})
		}
		emit(map[string]any{"type": "response.completed", "response": map[string]any{"id": fmt.Sprintf("response-%d", n), "usage": map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}}})
	}))
	defer upstream.Close()
	h.llm = llm.NewService(config.ModelConfig{}, usageProfile{agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "fixture-model", BaseURL: upstream.URL + "/v1", APIKey: "fixture"}})
	server := httptest.NewServer(mux)
	defer server.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "host-codex"))
	profile := agentruntime.Profile{Provider: "api", ModelID: "fixture-model", APIKey: "fixture-agent-token", BaseURL: server.URL + "/v1", Env: map[string]string{
		"CSGCLAW_CALLER_AGENT_ID": "agent-manager", "CSGCLAW_BASE_URL": server.URL, "CSGCLAW_ACCESS_TOKEN": "fixture-agent-token",
	}}
	rt := runtimecodex.New(runtimecodex.Dependencies{
		BinaryProvider: roomScopeBinary(binary),
		AgentHome:      func(string) (string, error) { return filepath.Join(home, "agent-manager"), nil },
		ResolveAgent: func(agentruntime.Handle) (runtimecodex.AgentRef, error) {
			return runtimecodex.AgentRef{ID: "agent-manager", Name: "manager", Profile: profile, MCPServers: map[string]any{}, RuntimeOptions: map[string]any{"memory_mode": "disabled"}}, nil
		},
	})
	defer rt.Close()
	h.svc = roomScopeRuntimeRecords{appTaskTestRecords: h.svc.(appTaskTestRecords), runtime: rt}
	records := h.svc.(roomScopeRuntimeRecords).records
	manager := records["agent-manager"]
	manager.RuntimeKind = "codex"
	records[manager.ID] = manager
	h.appPlatformAgents = map[string]string{}
	h.registerAppPlatformTools(manager.ID)
	defer h.CloseBrowser()
	rt.SetAgentMCPRevisionSource(h.platformCatalogRevision)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	handle, err := rt.New(ctx, agentruntime.Spec{RuntimeID: "rt-agent-manager", AgentID: "agent-manager", AgentName: "manager", Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := rt.EnsureEngineSession(ctx, handle.RuntimeID, roomToolConversation(t, room.ID, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Prompt(ctx, handle.RuntimeID, thread, prompt); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	firstTurn := stats
	mu.Unlock()
	if firstTurn.requests != len(calls)+1 || firstTurn.first == 0 {
		t.Fatal(firstTurn)
	}
	if name == "room_task_create" && len(h.roomTaskSvc.List(room.ID)) != 1 {
		t.Fatal("task missing")
	}
	// Reuse the same thread and explicitly request the revoked operation.
	// A worker-only definition proves the runtime refreshed its own catalog.
	if compact && name == "room_task_create" && !discover {
		mu.Lock()
		manager.Role = agent.RoleWorker
		records[manager.ID] = manager
		downgraded = true
		calls = nil
		stats = platformStats{}
		mu.Unlock()
		if err := rt.Prompt(ctx, handle.RuntimeID, thread, prompt); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if stats.requests != 1 || len(h.roomTaskSvc.List(room.ID)) != 1 {
			t.Fatal("unexpected downgrade turn")
		}
	}
	return firstTurn
}
