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

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/dshcli"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
	runtimecodex "csgclaw/internal/runtime/codex"
	runtimedsh "csgclaw/internal/runtime/dsh"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
	"github.com/go-chi/chi/v5"
)

type roomScopeRuntimeRecords struct {
	appTaskTestRecords
	runtime agentruntime.Runtime
}

func (r roomScopeRuntimeRecords) Runtime(string) (agentruntime.Runtime, error) {
	return r.runtime, nil
}

type roomScopeBinary string

func (b roomScopeBinary) Ensure(context.Context) (string, error) { return string(b), nil }

func TestAppRoomToolScopeNativeDSHE2E(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_DSH_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_DSH_BINARY to run native DSH MCP")
	}
	h := newAppTaskTestHandler(t)
	room, source := createAutonomousTaskFixture(t, h)
	queued, queuedSource := createAutonomousTaskFixture(t, h)
	h.SetParticipantService(participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID: "pt-dev", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
		ChannelUserRef: "user-dev", LifecycleStatus: participant.LifecycleStatusActive,
	}})))
	registry := worklease.NewRegistry(h.participant, h.im, worklease.NewBus())
	h.participantWork = registry
	for roomID, messageID := range map[string]string{room.ID: source.ID, queued.ID: queuedSource.ID} {
		if _, err := registry.StartOrRenew(context.Background(), worklease.ParticipantWorkLease{
			ParticipantID: "pt-dev", LeaseID: worklease.NewID(), RoomID: roomID,
			RequestID: messageID, Kind: apitypes.ParticipantWorkKindAgentTurn,
		}); err != nil {
			t.Fatal(err)
		}
	}
	h.registerAppRoomTools("agent-dev")
	var requests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/agents/agent-dev/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-agent-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.apps.Handler("agent-dev").ServeHTTP(w, r)
	})
	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body roomScopeModelRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		n := requests.Add(1)
		if n == 2 && !strings.Contains(string(body.Messages), source.Content) {
			t.Error("current DSH turn did not receive its unread message")
		}
		if n == 3 && !strings.Contains(string(body.Messages), "message operation must stay in the current collaboration room") {
			t.Error("DSH turn was allowed to read the queued room")
		}
		var name, args string
		if n <= 2 {
			name = "messages_read"
			target := room.ID
			if n == 2 {
				target = queued.ID
			}
			data, _ := json.Marshal(map[string]string{"room_id": target})
			args = string(data)
		}
		body.replyDSH(t, w, fmt.Sprintf("read-%d", n), name, args)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	result := runRoomScopeDSH(t, h, server, binary, room.ID, source.ID, "Read unread messages.", true)
	if result.Status != contract.TurnSucceeded || result.Output != "done" || requests.Load() != 3 {
		t.Fatalf("DSH turn: %+v, model requests=%d", result, requests.Load())
	}
}

// Force the three observed wrong choices through the real Codex MCP transport.
// Model responses are local fixtures, so the result is independent of sampling.
func TestAppRoomToolScopeBundledCodexE2E(t *testing.T) {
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
	wrongRoom := "room-" + strings.TrimPrefix(source.ID, "msg-")
	calls := []struct {
		name string
		args map[string]any
	}{
		{"agent_task_create", map[string]any{"agent_id": "agent-dev", "title": "Participation"}},
		{"message_send", map[string]any{"room_id": room.ID, "mention_id": "pt-dev", "content": "Participate"}},
		{"room_task_create", map[string]any{"room_id": wrongRoom, "source_message_id": source.ID, "title": "Participation"}},
		{"room_task_plan", map[string]any{"room_id": wrongRoom, "task_id": "task-1", "auto_start": true, "tasks": []map[string]any{{"id_ref": "dev", "title": "Participate", "assigned_to": "pt-dev"}}}},
		{"room_task_dispatch", map[string]any{"room_id": wrongRoom, "task_id": "task-2"}},
	}
	var requests atomic.Int32
	mux := chi.NewRouter()
	mux.HandleFunc("/api/v1/agents/{id}/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-agent-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.apps.Handler("agent-manager").ServeHTTP(w, r)
	})
	mux.HandleFunc("/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "invalid input", 400)
			return
		}
		n := int(requests.Add(1))
		input, _ := json.Marshal(body["input"])
		if n == 2 && !strings.Contains(string(input), "agent_task_create delivers to a private chat") {
			t.Error("private task error did not reach the model")
		}
		if n == 3 && !strings.Contains(string(input), "ordinary mentions do not dispatch Workers") {
			t.Error("ordinary mention error did not reach the model")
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
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	runRoomScopeCodex(t, h, server, binary, room.ID)
	if requests.Load() != int32(len(calls)+1) || len(h.agentTaskSvc.List()) != 0 {
		t.Fatal("wrong tool path created personal work or did not recover", requests.Load())
	}
	tasks := h.roomTaskSvc.List(room.ID)
	if len(tasks) != 2 || len(h.roomTaskSvc.List(wrongRoom)) != 0 {
		t.Fatal("room tasks were not bound to the active room", tasks)
	}
	child, ok := h.roomTaskSvc.Get(room.ID, "task-2")
	if !ok || child.ParentID != "task-1" || child.AssignedTo != "pt-dev" || child.Status != taskcore.StatusAssigned {
		t.Fatal("Worker child was not dispatched", child)
	}
}

func runRoomScopeDSH(t *testing.T, h *Handler, server *httptest.Server, binary, roomID, sourceID, prompt string, autonomous bool) contract.TurnResult {
	t.Helper()
	profile := agentruntime.Profile{ModelID: "fixture-model", BaseURL: server.URL + "/v1", APIKey: "fixture-model-token", Env: map[string]string{
		"CSGCLAW_CALLER_AGENT_ID": "agent-dev", "CSGCLAW_BASE_URL": server.URL, "CSGCLAW_ACCESS_TOKEN": "fixture-agent-token",
	}}
	ref := runtimedsh.AgentRef{ID: "agent-dev", RuntimeID: "rt-agent-dev", Profile: profile}
	home := t.TempDir()
	rt := runtimedsh.New(runtimedsh.Dependencies{
		ResolveBinary: func(context.Context) (dshcli.Info, error) {
			return dshcli.Info{Path: binary, Version: dshcli.DefaultVersion}, nil
		},
		ResolveAgent: func(agentruntime.Handle) (runtimedsh.AgentRef, error) { return ref, nil },
		AgentHome:    func(string) (string, error) { return home, nil },
	})
	defer rt.Close()
	h.svc = roomScopeRuntimeRecords{appTaskTestRecords: h.svc.(appTaskTestRecords), runtime: rt}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if err := rt.Provision(ctx, agentruntime.ProvisionRequest{RuntimeID: ref.RuntimeID, AgentID: ref.ID, Profile: profile}); err != nil {
		t.Fatal(err)
	}
	handle, err := rt.New(ctx, agentruntime.Spec{RuntimeID: ref.RuntimeID, AgentID: ref.ID, Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	conversation := contract.ConversationKey(roomToolConversation(t, roomID, ""))
	turn := channel.TurnContext{Autonomous: autonomous, RoomID: roomID, SourceMessageID: sourceID, ConversationKey: conversation}
	return rt.Conversation(handle.RuntimeID).Run(channel.WithTurnContext(ctx, turn), contract.TurnRequest{
		ID: "turn-a", ConversationKey: conversation, Input: []contract.InputPart{{Kind: contract.InputPartText, Text: prompt}},
	}, nil)
}

func runRoomScopeCodex(t *testing.T, h *Handler, server *httptest.Server, binary, roomID string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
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
	h.registerAppPlatformTaskTools("agent-manager")
	h.registerAppRoomTools("agent-manager")
	rt.SetAgentMCPRevisionSource(h.apps.Revision)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	handle, err := rt.New(ctx, agentruntime.Spec{RuntimeID: "rt-agent-manager", AgentID: "agent-manager", AgentName: "manager", Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := rt.EnsureEngineSession(ctx, handle.RuntimeID, roomToolConversation(t, roomID, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Prompt(ctx, handle.RuntimeID, thread, "Coordinate the current room"); err != nil {
		t.Fatal(err)
	}
}

// DSH uses Messages even when the model gateway translates upstream calls.
type roomScopeModelRequest struct {
	Messages, Input json.RawMessage
	Tools           []struct{ Name string }
}

func (r roomScopeModelRequest) replyDSH(t *testing.T, w http.ResponseWriter, id, name, args string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(kind string, data map[string]any) {
		data["type"] = kind
		raw, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
	}
	emit("message_start", map[string]any{"message": map[string]any{"id": id, "type": "message", "role": "assistant", "model": "fixture-model", "content": []any{}, "usage": map[string]int{"input_tokens": 100, "output_tokens": 0}}})
	stop := "end_turn"
	block := map[string]any{"type": "text", "text": ""}
	delta := map[string]any{"type": "text_delta", "text": "done"}
	if name != "" {
		var toolName string
		for _, tool := range r.Tools {
			if strings.HasSuffix(tool.Name, name) {
				toolName = tool.Name
				break
			}
		}
		if toolName == "" {
			t.Errorf("%s not advertised to DSH", name)
		}
		stop = "tool_use"
		block = map[string]any{"type": "tool_use", "id": id, "name": toolName, "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": args}
	}
	emit("content_block_start", map[string]any{"index": 0, "content_block": block})
	emit("content_block_delta", map[string]any{"index": 0, "delta": delta})
	emit("content_block_stop", map[string]any{"index": 0})
	emit("message_delta", map[string]any{"delta": map[string]string{"stop_reason": stop}, "usage": map[string]int{"output_tokens": 10}})
	emit("message_stop", map[string]any{})
}
