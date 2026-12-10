package agents

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/config"
	agentruntime "csgclaw/internal/runtime"
)

func TestToolControlUpdateRetriesPendingRestartWithoutAnotherChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	startErr := errors.New("fixture start failed")
	starts := 0
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", filepath.Join(t.TempDir(), "agents.json"),
		WithRuntime(fakeAgentRuntime{
			kind:    RuntimeKindCodex,
			restart: func(agentruntime.RuntimeConfigChange) (bool, error) { return true, nil },
			start: func(context.Context, agentruntime.Handle) (agentruntime.State, error) {
				starts++
				if starts == 1 {
					return agentruntime.StateStopped, startErr
				}
				return agentruntime.StateRunning, nil
			},
			info: func(context.Context, agentruntime.Handle) (agentruntime.Info, error) {
				return agentruntime.Info{State: agentruntime.StateRunning}, nil
			},
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	const id = "u-dev"
	profile := AgentProfile{Name: "dev", Provider: ProviderAPI, BaseURL: "https://fixture.example/v1", APIKey: "key", ModelID: "model", ProfileComplete: true}
	svc.agents[id] = Agent{
		ID: id, Name: "dev", RuntimeID: "rt-dev", RuntimeKind: RuntimeKindCodex, Role: RoleWorker,
		Status: string(agentruntime.StateRunning), DesiredState: DesiredStateRunning, ProfileComplete: true, AgentProfile: profile,
	}
	update := func() (contract.Agent, error) {
		current, err := svc.Get(t.Context(), id, contract.AgentGetOptions{})
		if err != nil {
			return contract.Agent{}, err
		}
		current.Spec.Runtime.Options = map[string]any{agentruntime.ToolStatesOption: map[string]any{"shell_tool": false}}
		return svc.Update(t.Context(), id, contract.AgentUpdateRequest{
			Spec: current.Spec, FieldMask: []string{"runtime.tool_states"}, ResourceVersion: current.ResourceVersion,
		})
	}
	if _, err := update(); !errors.Is(err, startErr) {
		t.Fatalf("first update error = %v, want %v", err, startErr)
	}
	applied, err := update()
	if err != nil || applied.Status.Model.EnvRestartRequired || starts != 2 {
		t.Fatalf("retry error = %v, pending = %t, starts = %d", err, applied.Status.Model.EnvRestartRequired, starts)
	}
	if _, err := update(); err != nil || starts != 2 {
		t.Fatalf("already applied update error = %v, starts = %d", err, starts)
	}
}
