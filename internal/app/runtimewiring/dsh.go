package runtimewiring

import (
	"context"
	"fmt"
	"strings"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/dshcli"
	agentruntime "csgclaw/internal/runtime"
	runtimedsh "csgclaw/internal/runtime/dsh"
)

func WithDSHRuntime() agent.ControllerOption {
	return withDSHRuntime(true)
}

func withDSHRuntime(roomProfiles bool) agent.ControllerOption {
	return func(s *agent.Controller) error {
		if s == nil {
			return fmt.Errorf("agent service is required")
		}
		host := s.RuntimeHost()
		deps := runtimedsh.Dependencies{
			DisableNativeMemory: true,
			ResolveBinary: func(ctx context.Context) (dshcli.Info, error) {
				return (dshcli.Provider{}).Resolve(ctx)
			},
			MaterializeMCPServers: func(ctx context.Context, agentID string, servers map[string]any) (map[string]any, error) {
				return s.MaterializeRuntimeMCPServers(ctx, agent.RuntimeKindDSH, agentID, servers)
			},
			ResolveAgent: func(h agentruntime.Handle) (runtimedsh.AgentRef, error) {
				got, err := host.ResolveAgent(h)
				if err != nil {
					return runtimedsh.AgentRef{}, err
				}
				profile, err := host.ResolveRuntimeProfile(h)
				if err != nil {
					return runtimedsh.AgentRef{}, err
				}
				return runtimedsh.AgentRef{
					ID:             got.ID,
					Name:           got.Name,
					RuntimeID:      strings.TrimSpace(got.RuntimeID),
					Instructions:   got.Instructions,
					RuntimeOptions: got.RuntimeOptions,
					MCPServers:     got.MCPServers,
					SkillStates:    got.SkillStates,
					Profile:        profile,
				}, nil
			},
			AgentHome: host.AgentHome,
		}
		if roomProfiles {
			deps.ResolveRoomProfile = s.TaskRuntimeProfile
		}
		return agent.WithRuntime(runtimedsh.New(deps))(s)
	}
}
