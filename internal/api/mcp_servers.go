package api

import (
	"context"
	agent "csgclaw/internal/agentengine/agents"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"csgclaw/internal/knowledgebase"
	"csgclaw/internal/mcp"
)

type mcpServerRequest struct {
	Config map[string]any `json:"config"`
	Name   string         `json:"name"`
}

func (h *Handler) handleMCPServers(w http.ResponseWriter, r *http.Request) {
	if h.mcp == nil {
		http.Error(w, "mcp service is not configured", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		servers, probesPending, err := h.mcp.ListAvailableServersWithStatus(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if r.URL.Query().Get("summary") == "true" {
			names := make([]string, 0, len(servers))
			for name := range servers {
				names = append(names, name)
			}
			writeJSON(w, http.StatusOK, mcpServerSummary(names, func(name string) bool {
				config, _ := servers[name].(map[string]any)
				return config["enabled"] != false
			}))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{mcp.ServersKey: servers, "probes_pending": probesPending})
	case http.MethodPost:
		req, err := decodeMCPServerRequest(r)
		if err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		state, err := h.mcp.CreateServer(r.Context(), req.Name, req.Config)
		if err != nil {
			writeMCPServerError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, state)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleMCPServerByName(w http.ResponseWriter, r *http.Request) {
	if h.mcp == nil {
		http.Error(w, "mcp service is not configured", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimSpace(pathValue(r, "name"))
	if name == "" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodPut:
		req, err := decodeMCPServerRequest(r)
		if err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		nextName := strings.TrimSpace(req.Name)
		state, err := h.mcp.UpdateServer(r.Context(), name, nextName, req.Config)
		if err != nil {
			writeMCPServerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	case http.MethodDelete:
		state, err := h.mcp.DeleteServer(r.Context(), name)
		if err != nil {
			writeMCPServerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, state)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) probeMCPServer(w http.ResponseWriter, r *http.Request) {
	if h.mcp == nil {
		http.Error(w, "mcp service is not configured", http.StatusServiceUnavailable)
		return
	}
	req, err := decodeMCPServerRequest(r)
	if err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if _, managed := knowledgebase.ManagedMetadataFromServer(req.Config); managed {
		connection, connectionErr := loadKnowledgeBaseConnection(r.Context())
		if connectionErr != nil {
			writeKnowledgeBaseError(w, connectionErr)
			return
		}
		prepared, prepareErr := knowledgebase.PrepareManagedServerProbe(r.Context(), req.Config, connection)
		if prepareErr != nil {
			writeKnowledgeBaseError(w, prepareErr)
			return
		}
		req.Config = prepared
	}
	result, err := h.mcp.ProbeServer(r.Context(), req.Name, req.Config)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, mcp.ErrInvalidServerConfig) {
			status = http.StatusBadRequest
		} else if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func decodeMCPServerRequest(r *http.Request) (mcpServerRequest, error) {
	var req mcpServerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return req, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Config == nil {
		return req, fmt.Errorf("config is required")
	}
	return req, nil
}

func writeMCPServerError(w http.ResponseWriter, err error) {
	if errors.Is(err, mcp.ErrRemoteServerInstallFailed) {
		writeCodedAPIError(w, http.StatusBadGateway, "remote_mcp_install_failed", err.Error())
		return
	}
	status := http.StatusBadRequest
	if errors.Is(err, mcp.ErrServerExists) {
		status = http.StatusConflict
	}
	if errors.Is(err, mcp.ErrServerNotFound) {
		status = http.StatusNotFound
	}
	http.Error(w, err.Error(), status)
}

type mcpSummary struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

func mcpServerSummary(names []string, enabled func(string) bool) []mcpSummary {
	sort.Strings(names)
	result := make([]mcpSummary, 0, len(names))
	for _, name := range names {
		result = append(result, mcpSummary{Name: name, Enabled: enabled(name)})
	}
	return result
}

func safeMCPViewForRequest(r *http.Request, view agent.MCPServersView) agent.MCPServersView {
	if appRequestAgentID(r) != "" {
		view.Servers = sanitizeMCPServersResponse(view.Servers)
	}
	return view
}
