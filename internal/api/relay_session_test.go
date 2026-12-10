package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/im"
)

func TestRelaySessionRecordsRemoteTurnsInOneLocalTask(t *testing.T) {
	var calls int
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, req agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		calls++
		if req.RoomConfiguration == nil || req.RoomConfiguration.Configuration.ExecutionMode != "read_only" {
			t.Fatalf("remote read-only policy was not applied: %+v", req.RoomConfiguration)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "local reply", Dispatched: true}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true}); err != nil {
		t.Fatal(err)
	}

	var roomID string
	for i, responseID := range []string{"resp_first", "resp_second"} {
		rec := performAgentSessionRequest(t, h, "agent-alpha", "relay-fixture", map[string]any{
			"input": "remote input", "relay_turn": map[string]string{"response_id": responseID, "execution_mode": "read_only"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("turn %d returned %d: %s", i, rec.Code, rec.Body)
		}
		var result agentSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		got := result.Metadata["room_id"]
		if got == "" || i > 0 && roomID != got {
			t.Fatalf("turn %d uses unexpected room %q (previous %q)", i, got, roomID)
		}
		roomID = got
	}
	room, ok := messages.Room(roomID)
	if !ok || !room.TaskSession || room.Description != "AgenticHub" || calls != 2 {
		t.Fatalf("unexpected mirrored task: %+v, calls %d", room, calls)
	}
	var content []string
	for _, message := range room.Messages {
		if message.Event == nil && message.Content != "" {
			content = append(content, message.Content)
		}
	}
	if got := strings.Join(content, ","); got != "remote input,local reply,remote input,local reply" {
		t.Fatalf("unexpected transcript %q", got)
	}

	h.serverNoAuth = true
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-alpha/sessions/relay-fixture/responses",
		strings.NewReader(`{"input":"spoof","relay_turn":{"response_id":"spoof","execution_mode":"standard"}}`))
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || calls != 2 {
		t.Fatalf("unauthenticated request made a relay turn: %d %s", rec.Code, rec.Body)
	}
}
