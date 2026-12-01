package api

import (
	"context"
	"net/http"
	"time"

	"csgclaw/internal/mcp"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func (h *Handler) marketplaceMCPProxy() http.Handler {
	handler := mcpsdk.NewStreamableHTTPHandler(func(r *http.Request) *mcpsdk.Server {
		agentID, name := pathValue(r, "agent_id"), pathValue(r, "name")
		return mcp.NewMarketplaceRuntimeServer(name, func() (map[string]any, error) {
			record, ok := h.svc.Agent(agentID)
			if !ok {
				return nil, mcp.ErrServerNotFound
			}
			binding, _ := record.MCPServers[name].(map[string]any)
			return mcp.PrepareMarketplaceRuntimeConnection(binding)
		})
	}, &mcpsdk.StreamableHTTPOptions{JSONResponse: true, SessionTimeout: 30 * time.Minute})

	authenticate := mcpauth.RequireBearerToken(func(_ context.Context, token string, r *http.Request) (*mcpauth.TokenInfo, error) {
		agentID, name := pathValue(r, "agent_id"), pathValue(r, "name")
		if h.svc == nil || !mcp.ValidMarketplaceRuntimeProxyToken(agentID, name, token) {
			return nil, mcpauth.ErrInvalidToken
		}
		// The transport checks this identity on requests that reuse a session.
		return &mcpauth.TokenInfo{UserID: mcp.MarketplaceRuntimeProxyURL("", agentID, name)}, nil
	}, &mcpauth.RequireBearerTokenOptions{AllowMissingExpiration: true})
	return authenticate(handler)
}
