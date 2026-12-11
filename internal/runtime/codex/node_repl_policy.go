package codex

import (
	"context"
	"encoding/json"
	"fmt"

	agentruntime "csgclaw/internal/runtime"
)

type nodeREPLThreadPolicy struct {
	workspace  string
	overridden bool
}

type nodeREPLConfig struct {
	configured bool
	enabled    bool
}

func (s *liveSession) readNodeREPLConfig(ctx context.Context, workspace string) (nodeREPLConfig, error) {
	raw, err := s.appClient.request(ctx, "config/read", map[string]any{"cwd": workspace})
	if err != nil {
		return nodeREPLConfig{}, fmt.Errorf("read effective Codex MCP configuration: %w", err)
	}
	var effective struct {
		Config struct {
			MCPServers map[string]struct {
				Enabled *bool `json:"enabled"`
			} `json:"mcp_servers"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &effective); err != nil {
		return nodeREPLConfig{}, fmt.Errorf("decode effective Codex MCP configuration: %w", err)
	}
	server, exists := effective.Config.MCPServers["node_repl"]
	return nodeREPLConfig{configured: exists, enabled: exists && (server.Enabled == nil || *server.Enabled)}, nil
}

func (s *liveSession) configuredThreadRequest(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	if s.spec.ExecutionMode != ExecutionModeReadOnly && agentruntime.ToolEnabled(s.spec.ToolOptions, "shell_tool") {
		return s.appClient.startupRequest(ctx, method, params)
	}

	s.mcpReloadMu.Lock()
	defer s.mcpReloadMu.Unlock()
	workspace, _ := params["cwd"].(string)
	repl, err := s.readNodeREPLConfig(ctx, workspace)
	if err != nil {
		return nil, err
	}
	// A trusted project can enable Node REPL over the managed home config.
	// Apply an override only when needed; an orphan override on reload
	// creates an invalid MCP entry when the original transport is removed.
	if repl.enabled {
		config, _ := params["config"].(map[string]any)
		if config == nil {
			config = make(map[string]any)
			params["config"] = config
		}
		config["mcp_servers.node_repl.enabled"] = false
	}
	result, err := s.appClient.startupRequest(ctx, method, params)
	if err == nil {
		if s.nodeREPLThreadPolicies == nil {
			s.nodeREPLThreadPolicies = make(map[nodeREPLThreadPolicy]struct{})
		}
		s.nodeREPLThreadPolicies[nodeREPLThreadPolicy{workspace: workspace, overridden: repl.enabled}] = struct{}{}
	}
	return result, err
}

// Called with mcpReloadMu held. Codex reuses the original thread overrides
// on reload, so a changed project policy has to be applied on cold resume.
func (s *liveSession) checkNodeREPLReload(ctx context.Context) error {
	configs := make(map[string]nodeREPLConfig, len(s.nodeREPLThreadPolicies))
	for policy := range s.nodeREPLThreadPolicies {
		repl, ok := configs[policy.workspace]
		if !ok {
			var err error
			repl, err = s.readNodeREPLConfig(ctx, policy.workspace)
			if err != nil {
				return err
			}
			configs[policy.workspace] = repl
		}
		if (repl.enabled && !policy.overridden) || (!repl.configured && policy.overridden) {
			return fmt.Errorf("project Node REPL configuration changed while it is disabled; restart the agent to reload MCP tools")
		}
	}
	return nil
}
