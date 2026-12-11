package apps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type gitLabCatalogRequest struct {
	done  chan struct{}
	tools []*mcp.Tool
}

// Share only successful discoveries within a restore batch. Each binding
// still initializes its own session and checks its own credentials.
func discoverAppTools(ctx context.Context, appID, endpoint string, conn *connection) ([]*mcp.Tool, bool, error) {
	discover := func() ([]*mcp.Tool, bool, error) {
		tools, err := listTools(ctx, conn.session)
		return tools, false, err
	}
	cache, _ := ctx.Value(connectorResolveCacheKey{}).(*connectorResolveCache)
	auth := conn.httpAuth
	init := conn.session.InitializeResult()
	if appID != "gitlab" || cache == nil || auth == nil || auth.platformToken != nil || conn.tokens != nil ||
		conn.session.ID() != "" || init == nil || init.Capabilities == nil || init.Capabilities.Tools == nil ||
		init.Capabilities.Tools.ListChanged {
		return discover()
	}
	identity, err := json.Marshal(struct {
		Endpoint string
		Headers  http.Header
		Init     *mcp.InitializeResult
	}{endpoint, auth.headers, init})
	if err != nil {
		return discover()
	}
	key := sha256.Sum256(identity)
	cache.mu.Lock()
	request := cache.gitLabCatalogs[key]
	if request != nil {
		cache.mu.Unlock()
		select {
		case <-request.done:
			if request.tools != nil {
				return request.tools, true, nil
			}
			return discover()
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	if cache.gitLabCatalogs == nil {
		cache.gitLabCatalogs = make(map[[32]byte]*gitLabCatalogRequest)
	}
	request = &gitLabCatalogRequest{done: make(chan struct{})}
	cache.gitLabCatalogs[key] = request
	cache.mu.Unlock()

	tools, _, err := discover()
	if err == nil {
		request.tools = tools
	}
	close(request.done)
	return tools, false, err
}
