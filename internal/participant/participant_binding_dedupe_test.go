package participant

import (
	"context"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/im"
)

// A repeated bind used to mint "<slug>-<random>" whenever the caller omitted an
// ID, so one agent ended up with several participants and the room ran several
// copies of the same worker. Rebinding an agent must return the existing record.
func TestCreateWithoutIDReusesExistingParticipantForSameAgent(t *testing.T) {
	agentSvc := mustNewAgentService(t)
	imSvc := im.NewService()
	store := NewMemoryStore(nil)
	svc := NewService(store, WithAgentEngine(agentengine.New(agentSvc)), WithIMService(imSvc))

	first, err := svc.Create(context.Background(), CreateRequest{
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "pr-lead",
		ChannelUser: ChannelUserSpec{
			Ref:  "u-pr-lead",
			Kind: ChannelUserKindLocalUserID,
		},
		AgentBinding: AgentBindingSpec{
			Mode: BindingModeCreate,
			Agent: &agent.CreateAgentSpec{
				Name:        "pr-lead",
				Role:        agent.RoleWorker,
				RuntimeKind: agent.RuntimeKindCodex,
				Image:       "agent-image:test",
			},
		},
	})
	if err != nil {
		t.Fatalf("first Create() error = %v", err)
	}

	second, err := svc.Create(context.Background(), CreateRequest{
		Channel: ChannelCSGClaw,
		Type:    TypeAgent,
		Name:    "pr-lead",
		ChannelUser: ChannelUserSpec{
			Ref:  first.ChannelUserRef,
			Kind: ChannelUserKindLocalUserID,
		},
		AgentBinding: AgentBindingSpec{
			Mode:    BindingModeReuse,
			AgentID: first.AgentID,
		},
	})
	if err != nil {
		t.Fatalf("second Create() error = %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("participant id = %q, want %q: a re-bind must reuse the existing participant", second.ID, first.ID)
	}
	if items := store.List(ListOptions{Channel: ChannelCSGClaw, AgentID: first.AgentID}); len(items) != 1 {
		t.Fatalf("participants for agent %q = %d, want 1: %#v", first.AgentID, len(items), items)
	}
}
