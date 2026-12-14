package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

func TestSessionResourcesAreResolvedAtExecutionAndDoNotPersistToNextTurn(t *testing.T) {
	item := sessionCodexAgent("worker", "Worker")
	item.MCPServers = map[string]any{"search": map[string]any{"url": "https://fixture.invalid/mcp", "display_name": "Runtime search"}}
	var inputs []string
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		inputs = append(inputs, sessionTurnText(request))
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "ok"}
	}}
	h, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{item}, engine, "")
	h.EnableConversationResources()
	refs := []apitypes.ResourceReference{{Source: "mcp", ID: "search"}}
	response := performAgentSessionRequest(t, h, "worker", "session", map[string]any{"input": "inspect", "resource_refs": refs})
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	if len(inputs) != 1 || !strings.Contains(inputs[0], "Runtime search") || !strings.Contains(inputs[0], `"id":"search"`) {
		t.Fatalf("resource missing from runtime input: %v", inputs)
	}
	response = performAgentSessionRequest(t, h, "worker", "session", map[string]any{"input": "next"})
	if response.Code != http.StatusOK || len(inputs) != 2 || inputs[1] != "next" {
		t.Fatalf("selection leaked into next turn: %v %s", inputs, response.Body.String())
	}
	for _, payload := range []map[string]any{
		{"input": "inspect", "resource_refs": []apitypes.ResourceReference{{Source: "mcp", ID: "missing"}}},
		{"input": "", "resource_refs": refs},
		{"input": "inspect", "resource_refs": []apitypes.ResourceReference{{Source: "skill", ID: "../escape"}}},
	} {
		response = performAgentSessionRequest(t, h, "worker", "session", payload)
		if response.Code < 400 || len(inputs) != 2 {
			t.Fatalf("invalid selection executed: status=%d input=%v", response.Code, inputs)
		}
	}
}

func TestRelayTranscriptPreservesResolvedResourceTags(t *testing.T) {
	item := sessionCodexAgent("worker", "Worker")
	item.MCPServers = map[string]any{"search": map[string]any{"url": "https://fixture.invalid/mcp", "display_name": "Runtime search"}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{item}, &fakeSessionEngine{}, "")
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: item.ID, Name: item.Name, Role: "worker", SkipDirectRoom: true}); err != nil {
		t.Fatal(err)
	}
	h.EnableConversationResources()
	h.imBus = im.NewBus()
	events, unsubscribe := h.imBus.Subscribe()
	defer unsubscribe()
	rec := performAgentSessionRequest(t, h, item.ID, "relay-resource-tags", map[string]any{
		"input":         "inspect",
		"resource_refs": []apitypes.ResourceReference{{Source: "mcp", ID: "search"}},
		"relay_turn":    map[string]string{"response_id": "resp_selection", "execution_mode": "standard", "caller_device": "Evan"},
	})
	var response agentSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("Relay turn returned %d: %s", rec.Code, rec.Body)
	}
	room, ok := messages.Room(response.Metadata["room_id"])
	if !ok || len(room.Messages) != 3 {
		t.Fatalf("unexpected Relay transcript: %+v", room.Messages)
	}
	assertSelection := func(msg im.Message) {
		t.Helper()
		snapshot := apitypes.ResourceSelectionFromMetadata(msg.Metadata)
		if msg.Content != "inspect" || msg.Metadata["relay_device"] != "Evan" || snapshot == nil || len(snapshot.Refs) != 1 ||
			snapshot.Refs[0].Name != "Runtime search" || snapshot.Refs[0].ID != "search" || snapshot.Refs[0].Type != apitypes.ResourceTypeConnector {
			t.Fatalf("input lost resource or device metadata: %+v", msg)
		}
	}
	assertSelection(room.Messages[1])
	if apitypes.ResourceSelectionFromMetadata(room.Messages[2].Metadata) != nil {
		t.Fatal("agent reply inherited the user's resource selection")
	}
	select {
	case event := <-events:
		if event.Message == nil {
			t.Fatalf("missing live transcript message: %+v", event)
		}
		assertSelection(*event.Message)
	default:
		t.Fatal("resource selection was not broadcast")
	}

	skill := &apitypes.ResourceSelection{Version: 1, AgentID: item.ID, Refs: []apitypes.ResourceSnapshot{{
		ResourceReference: apitypes.ResourceReference{Source: apitypes.ResourceSourceSkill, ID: "review"},
		Type:              apitypes.ResourceTypeSkill, Name: "Review",
	}}}
	msg, err := h.recordRelaySessionMessage(item.ID, "relay-resource-tags", room.ID, im.AdminUserID, "resp_skill:input", "", nil, nil, skill)
	if snapshot := apitypes.ResourceSelectionFromMetadata(msg.Metadata); err != nil || msg.ID == "" || !snapshot.SingleSkill() {
		t.Fatalf("skill-only input was not recorded: %+v %v", msg, err)
	}
}
