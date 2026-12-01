package agents

import (
	"context"
	"fmt"
	"strings"

	"csgclaw/internal/knowledgebase"
	"csgclaw/internal/mcp"
	"csgclaw/internal/mcpschema"
	"csgclaw/internal/opencsgmcp"
	"csgclaw/internal/utils"
)

func (s *Controller) materializeRuntimeMCPServers(ctx context.Context, runtimeKind, agentID string, servers map[string]any) (map[string]any, error) {
	if servers == nil {
		return cloneMCPServers(servers), nil
	}
	prepared, err := opencsgmcp.RuntimeServers(
		mcpschema.EnabledServers(servers),
		s.mcpProxyBaseURL(runtimeKind),
		strings.TrimSpace(s.server.AccessToken),
	)
	if err != nil {
		return nil, err
	}
	prepared, err = knowledgebase.RuntimeServers(
		prepared,
		s.mcpProxyBaseURL(runtimeKind),
		strings.TrimSpace(s.server.AccessToken),
	)
	if err != nil {
		return nil, err
	}
	proxyURL := s.mcpProxyBaseURL(runtimeKind)
	for name, raw := range prepared {
		entry, ok := raw.(map[string]any)
		if !ok || !mcp.NeedsMarketplaceRuntimeProxy(entry) {
			continue
		}
		if proxyURL == "" {
			return nil, fmt.Errorf("materialize marketplace MCP %q: CSGClaw proxy URL is unavailable", name)
		}
		entry["url"] = mcp.MarketplaceRuntimeProxyURL(proxyURL, agentID, name)
		entry["transport"] = "streamable-http"
		entry["headers"] = map[string]any{"Authorization": "Bearer " + mcp.MarketplaceRuntimeProxyToken(agentID, name)}
		delete(entry, "bearer_token_env_var")
		delete(entry, "env_http_headers")
		delete(entry, "http_headers")
		delete(entry, mcp.ManagedMetaKey)
	}
	for name, raw := range servers {
		if entry, ok := raw.(map[string]any); ok && !mcpschema.ServerEnabled(entry) {
			entry = utils.CloneAnyMap(entry)
			if _, managed := knowledgebase.ManagedMetadataFromServer(entry); managed {
				if existing, ok := entry["headers"].(map[string]any); ok {
					headers := utils.CloneAnyMap(existing)
					for headerName := range headers {
						if strings.EqualFold(strings.TrimSpace(headerName), "Authorization") {
							delete(headers, headerName)
						}
					}
					if len(headers) == 0 {
						delete(entry, "headers")
					} else {
						entry["headers"] = headers
					}
				}
			}
			if meta, ok := entry[opencsgmcp.ManagedMetaKey].(map[string]any); ok {
				meta = utils.CloneAnyMap(meta)
				entry[opencsgmcp.ManagedMetaKey] = meta
				delete(meta, opencsgmcp.ManagedMetaNamespace)
				if len(meta) == 0 {
					delete(entry, opencsgmcp.ManagedMetaKey)
				}
			}
			prepared[name] = entry
		}
	}
	mcpschema.StripPresentation(prepared)
	return prepared, nil
}

func (s *Controller) mcpProxyBaseURL(runtimeKind string) string {
	if isHostRuntimeKind(runtimeKind) {
		return ResolveLocalRuntimeBaseURL(s.server)
	}
	return s.resolveManagerBaseURL(s.server)
}

// MaterializeRuntimeMCPServers resolves template-safe MCP declarations into
// runtime-only connections. Runtime adapters use this when rebuilding a live
// session from the persisted Agent, whose MCP configuration intentionally does
// not contain credentials.
func (s *Controller) MaterializeRuntimeMCPServers(ctx context.Context, runtimeKind, agentID string, servers map[string]any) (map[string]any, error) {
	return s.materializeRuntimeMCPServers(ctx, runtimeKind, agentID, servers)
}
