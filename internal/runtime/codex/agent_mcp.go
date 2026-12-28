package codex

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"

	"csgclaw/internal/computeruse"
	agentruntime "csgclaw/internal/runtime"
)

const (
	AgentMCPServerName  = "csgclaw"
	agentAccessTokenEnv = "CSGCLAW_ACCESS_TOKEN"
)

// SetAgentMCPRevisionSource binds the durable App catalog after services have
// been constructed. The source is read on both startup and every prompt.
func (r *Runtime) SetAgentMCPRevisionSource(source func(string) uint64) {
	r.mcpCatalogMu.Lock()
	r.mcpCatalogRevisionSource = source
	r.mcpCatalogMu.Unlock()
}

func (r *Runtime) agentMCPRevision(agentID string) uint64 {
	r.mcpCatalogMu.RLock()
	revision := r.mcpCatalogRevisions[agentID]
	source := r.mcpCatalogRevisionSource
	r.mcpCatalogMu.RUnlock()
	if source != nil {
		revision = max(revision, source(agentID))
	}
	return revision
}

// projectAgentMCP preserves manual configuration while adding the platform
// connection only to the runtime projection, never to the Agent's MCP state.
func (r *Runtime) projectAgentMCP(profile agentruntime.Profile, manual map[string]any, current string) (map[string]any, error) {
	agentID := strings.TrimSpace(profile.Env["CSGCLAW_CALLER_AGENT_ID"])
	baseURL := strings.TrimRight(strings.TrimSpace(profile.Env["CSGCLAW_BASE_URL"]), "/")
	if agentID == "" || baseURL == "" || strings.TrimSpace(profile.Env[agentAccessTokenEnv]) == "" {
		return manual, nil
	}
	servers := maps.Clone(manual)
	if manual == nil {
		var err error
		servers, err = parseCodexMCPServers(current)
		if err != nil {
			return nil, fmt.Errorf("preserve manual MCP configuration: %w", err)
		}
	}
	if servers == nil {
		servers = make(map[string]any)
	}
	// The platform catalog is essential to every Agent turn. Optional MCP startup
	// can omit a slow or refreshing catalog and make connected tools look absent.
	servers[AgentMCPServerName] = map[string]any{
		"url":                  baseURL + "/api/v1/agents/" + url.PathEscape(agentID) + "/mcp?catalog_revision=" + strconv.FormatUint(r.agentMCPRevision(agentID), 10),
		"bearer_token_env_var": agentAccessTokenEnv,
		"enabled":              true,
		"required":             true,
		// Let the server finish an extended desktop approval before Codex cancels the call.
		"tool_timeout_sec": int(computeruse.ApprovalWait().Seconds()+computeruse.ApprovalExtension.Seconds()) + 30,
	}
	return servers, nil
}

// RefreshAgentMCP updates a live app-server without replacing its threads.
// Stopped Agents pick up the latest revision on startup. A failed reload stays
// pending and is retried before the next turn.
func (r *Runtime) RefreshAgentMCP(ctx context.Context, agentID string, revision uint64) error {
	agentID = canonicalRuntimeAgentID(agentID)
	r.mcpCatalogMu.Lock()
	if r.mcpCatalogRevisions == nil {
		r.mcpCatalogRevisions = make(map[string]uint64)
	}
	r.mcpCatalogRevisions[agentID] = max(r.mcpCatalogRevisions[agentID], revision)
	r.mcpCatalogMu.Unlock()
	manager, ok := r.currentSessionManager().(*appServerManager)
	if !ok {
		return nil
	}
	manager.mu.RLock()
	var handle SessionHandle
	for runtimeID, live := range manager.sessions {
		if live.spec.AgentID == agentID {
			handle.RuntimeID = runtimeID
			break
		}
	}
	manager.mu.RUnlock()
	if handle.RuntimeID == "" {
		return nil
	}
	return r.refreshSessionMCP(ctx, handle)
}

func (r *Runtime) refreshSessionMCP(ctx context.Context, handle SessionHandle) error {
	manager, ok := r.currentSessionManager().(*appServerManager)
	if !ok {
		return nil
	}
	manager.mu.RLock()
	live := manager.sessions[handle.RuntimeID]
	manager.mu.RUnlock()
	if live == nil {
		return nil
	}
	live.mcpReloadMu.Lock()
	defer live.mcpReloadMu.Unlock()
	revision := r.agentMCPRevision(live.spec.AgentID)
	if live.mcpCatalogRevision == revision {
		return nil
	}
	ref, err := r.resolveAgent(agentruntime.Handle{RuntimeID: handle.RuntimeID})
	if err != nil {
		return err
	}
	servers, err := r.runtimeMCPServers(ctx, live.spec.AgentID, ref.MCPServers)
	if err != nil {
		return fmt.Errorf("materialize Codex MCP servers for catalog refresh: %w", err)
	}
	if err := r.seedCodexHomeConfig(live.spec.CodexHomeDir, live.spec.WorkspaceDir, ref.Profile.Normalized(), ref.RuntimeOptions, servers, live.spec.ModelCatalog...); err != nil {
		return err
	}
	if err := live.checkNodeREPLReload(ctx); err != nil {
		return err
	}
	if live.shared != nil {
		if live.staleCatalogs == nil {
			live.staleCatalogs = make(map[string]uint64)
		}
		live.shared.mu.RLock()
		for id, owner := range live.shared.owners {
			if owner == live {
				live.staleCatalogs[id] = revision
			}
		}
		live.shared.mu.RUnlock()
	} else if _, err := live.appClient.request(ctx, "config/mcpServer/reload", map[string]any{}); err != nil {
		return fmt.Errorf("refresh Agent MCP catalog: %w", err)
	}
	live.mcpCatalogRevision = revision
	return nil
}

// Thread overrides survive global MCP reloads. In shared mode refresh only
// this Agent's stale thread at its next turn boundary, never a live peer.
func (m *appServerManager) refreshThreadCatalog(ctx context.Context, l *liveSession, id string) error {
	l.mcpReloadMu.Lock()
	revision, stale := l.staleCatalogs[id]
	l.mcpReloadMu.Unlock()
	if !stale {
		return nil
	}
	// Codex creates the rollout only on the first turn. A catalog change
	// racing thread/start must stay pending until this thread can resume.
	l.mu.Lock()
	unused := l.unusedThreads[id]
	l.mu.Unlock()
	if unused {
		return nil
	}
	if _, err := l.appClient.request(ctx, "thread/unsubscribe", map[string]string{"threadId": id}); err != nil {
		return err
	}
	resumed, err := m.resumeThread(ctx, l, id)
	if err != nil {
		return err
	}
	if resumed != id {
		return fmt.Errorf("MCP refresh changed the Codex thread")
	}
	l.mcpReloadMu.Lock()
	if l.staleCatalogs[id] == revision {
		delete(l.staleCatalogs, id)
	}
	l.mcpReloadMu.Unlock()
	return nil
}

func (l *liveSession) catalogRevision() uint64 {
	l.mcpReloadMu.Lock()
	defer l.mcpReloadMu.Unlock()
	return l.mcpCatalogRevision
}

// A refresh can finish while the thread RPC is in flight. Register before
// checking its revision so a later refresh is guaranteed to see the owner.
func (l *liveSession) bindThread(id string, revision uint64, created bool) error {
	p := l.shared
	if err := p.bind(id, l); err != nil {
		p.unsubscribeUnbound(id)
		return err
	}
	if created {
		if err := markSharedThread(l, id); err != nil {
			p.mu.Lock()
			if p.owners[id] == l {
				delete(p.owners, id)
			}
			p.mu.Unlock()
			p.unsubscribeUnbound(id)
			return err
		}
	}
	l.mcpReloadMu.Lock()
	defer l.mcpReloadMu.Unlock()
	if revision != l.mcpCatalogRevision {
		if l.staleCatalogs == nil {
			l.staleCatalogs = make(map[string]uint64)
		}
		l.staleCatalogs[id] = l.mcpCatalogRevision
	}
	return nil
}
