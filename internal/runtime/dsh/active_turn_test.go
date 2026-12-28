package dsh

import (
	"context"
	"testing"

	"csgclaw/internal/agentengine/contract"
)

func TestActiveTurnRequiresMatchingLiveDSHSession(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	proc := &process{meta: runtimeMetadata{AgentID: "agent-alice"}, active: map[string]*activeTurn{
		"one": {ctx: ctx, request: contract.TurnRequest{ID: "turn-one"}},
		"two": {ctx: t.Context(), request: contract.TurnRequest{ID: "turn-two"}},
	}}
	rt := &Runtime{processes: map[string]*process{"rt-alice": proc}}
	check := func(agent, session string, want contract.TurnID) {
		t.Helper()
		got, turn := rt.ActiveTurn(agent, session)
		if got != want || (want == "") != (turn == nil) || want != "" && turn != proc.active[session].ctx {
			t.Errorf("ActiveTurn(%q, %q) = %q, want %q and its matching context", agent, session, got, want)
		}
	}
	check("agent-alice", "one", "turn-one")
	check("agent-bob", "one", "")
	check("agent-alice", "unknown", "")
	cancel()
	check("agent-alice", "one", "")
	check("agent-alice", "two", "turn-two")
	delete(proc.active, "two")
	check("agent-alice", "two", "")
}
