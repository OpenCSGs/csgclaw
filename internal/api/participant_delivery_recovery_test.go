package api

import (
	"context"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	agentruntime "csgclaw/internal/runtime"
)

func TestParticipantDeliveryRecoveryRespectsExplicitStop(t *testing.T) {
	explicit := completeWorkerAgent("u-explicit", "explicit")
	explicit.Status = string(agentruntime.StateStopped)
	explicit.DesiredState = agent.DesiredStateStopped
	legacy := completeWorkerAgent("u-legacy", "legacy")
	legacy.Status = string(agentruntime.StateStopped)
	legacy.DesiredState = ""

	svc, _ := mustNewSeededServiceWithPath(t, []agent.Agent{explicit, legacy})
	t.Cleanup(func() { _ = svc.Close() })
	// DesiredState is json:"-" on agent.Agent, so seeding cannot persist it.
	// Persist the explicit stop through the same path production uses.
	if _, err := svc.SetDesiredState(explicit.ID, agent.DesiredStateStopped, false); err != nil {
		t.Fatalf("SetDesiredState(explicit) error = %v", err)
	}
	engine := agentengine.New(svc)
	handler := &Handler{svc: svc, agentEngine: engine, agentRuntime: svc, workspace: svc.Workspace(), agentModels: svc.Models()}

	ctx := context.Background()
	cases := []struct {
		id   string
		want agentengine.AgentDesiredState
	}{
		{id: explicit.ID, want: agentengine.AgentDesiredStateStopped},
		{id: legacy.ID, want: agentengine.AgentDesiredStateRunning},
	}
	for _, tc := range cases {
		view, err := engine.Agents().Get(ctx, tc.id, agentengine.AgentGetOptions{IncludePersistedDesiredState: true})
		if err != nil {
			t.Fatalf("Get(%s) error = %v", tc.id, err)
		}
		if err := handler.applyParticipantDeliveryRecoveryPolicy(ctx, engine, view); err != nil {
			t.Fatalf("applyParticipantDeliveryRecoveryPolicy(%s) error = %v", tc.id, err)
		}
		got, err := engine.Agents().Get(ctx, tc.id, agentengine.AgentGetOptions{})
		if err != nil {
			t.Fatalf("reload Get(%s) error = %v", tc.id, err)
		}
		if got.Spec.DesiredState != tc.want {
			t.Fatalf("%s desired state = %q, want %q", tc.id, got.Spec.DesiredState, tc.want)
		}
	}
}
