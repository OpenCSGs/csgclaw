package api

import (
	"net/http"
	"strings"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/llm"

	"github.com/go-chi/chi/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type WorkerGateway struct{ Token, EnrollmentURL string }

// NewWorkerBridge exposes only the loopback routes used by the native
// harnesses. It uses the same Agent-scoped authorization and model handlers as
// serve. The Worker listener never exposes Web, IM, or public session routes.
func NewWorkerBridge(controller *agents.Controller, engine agentengine.Interface, model *llm.Service, gateway ...WorkerGateway) http.Handler {
	h := &Handler{svc: controller, workspace: controller.Workspace(), agentEngine: engine, llm: model}
	mux := chi.NewRouter()
	if len(gateway) == 1 && gateway[0].Token != "" {
		if base, ok := strings.CutSuffix(gateway[0].EnrollmentURL, "/credential"); ok && base != "" {
			h.serverAccessToken = gateway[0].Token
			h.workerGateway = base + "/tools"
			mux.HandleFunc("/api/v1/opencsg-mcp-gateway/mcp", h.handleOpenCSGMCPGatewayProxy)
			const path = "/api/v1/agents/{id}/mcp-file-bridge/{server}"
			mux.HandleFunc(path, h.handleMCPFileBridge)
		}
	}
	// Hosted platform tools that require an IM or application service cannot
	// be registered here. Operator-provisioned MCP servers are configured
	// directly in the harness and have their own transport.
	server := mcp.NewServer(&mcp.Implementation{Name: "csgclaw-worker", Version: "1"}, nil)
	bridge := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{JSONResponse: true})
	mux.Handle("/api/v1/agents/{id}/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.authorizesAgentToken(pathValue(r, "id"), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		bridge.ServeHTTP(w, r)
	}))
	mux.Route("/api/v1/agents/{id}/llm", h.agentLLMRoutes)
	return mux
}
