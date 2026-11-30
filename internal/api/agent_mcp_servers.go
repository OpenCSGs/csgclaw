package api

import (
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/knowledgebase"
	"csgclaw/internal/mcp"
	"csgclaw/internal/mcpschema"
	"csgclaw/internal/resourcequery"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type batchAddAgentMCPServersRequest struct {
	Names            []string `json:"names"`
	KnowledgeBaseIDs []int64  `json:"knowledge_base_ids,omitempty"`
	Enabled          *bool    `json:"enabled,omitempty"`
}

type batchDeleteAgentMCPServersRequest struct {
	Names []string `json:"names"`
}

func (h *Handler) handleAgentMCPServersByID(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(pathValue(r, "id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	query, err := parseResourceQuery(r)
	if err != nil {
		writeResourceQueryError(w, err)
		return
	}
	current, err := h.agentEngine.Agents().Get(r.Context(), id, agentengine.AgentGetOptions{AdoptMCPServers: true})
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("ETag", strconv.Quote(current.ResourceVersion))
	if r.URL.Query().Get("summary") == "true" {
		var names []string
		kind := r.URL.Query().Get("kind")
		for name, config := range current.Spec.MCPServers {
			_, knowledge := knowledgebase.ManagedMetadataFromServer(map[string]any(config))
			if kind == "" || (kind == "knowledge") == knowledge {
				names = append(names, name)
			}
		}
		writeJSON(w, http.StatusOK, mcpServerSummary(names, func(name string) bool { return current.Spec.MCPServers[name]["enabled"] != false }))
		return
	}

	if query != nil {
		kind := r.URL.Query().Get("kind")
		if kind != "" && kind != "mcp" && kind != "knowledge" {
			writeResourceQueryError(w, resourcequery.ErrInvalid)
			return
		}
		entries := make([]resourcequery.Entry, 0, len(current.Spec.MCPServers))
		for name, config := range current.Spec.MCPServers {
			_, isKnowledge := knowledgebase.ManagedMetadataFromServer(map[string]any(config))
			if kind != "" && (kind == "knowledge") != isKnowledge {
				continue
			}
			entries = append(entries, resourcequery.Entry{Name: name, Enabled: config["enabled"] != false})
		}
		scope := id
		if kind != "" {
			scope += ":" + kind
		}
		names, meta, err := resourcequery.Select(entries, *query, scope)
		if err != nil {
			writeResourceQueryError(w, err)
			return
		}
		type entry struct {
			Name   string                      `json:"name"`
			Config agentengine.MCPServerConfig `json:"config"`
		}
		items := make([]entry, 0, len(names))
		for _, name := range names {
			items = append(items, entry{Name: name, Config: current.Spec.MCPServers[name]})
		}
		writeJSON(w, http.StatusOK, resourcePage[entry]{Items: items, Metadata: meta})
		return
	}
	writeJSON(w, http.StatusOK, agent.MCPServersView{AgentID: current.ID, RuntimeKind: current.Status.RuntimeKind, Servers: serviceMCPServers(current.Spec.MCPServers)})
}

func (h *Handler) handleBatchAddAgentMCPServers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	if h.mcp == nil {
		http.Error(w, "mcp service is not configured", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(pathValue(r, "id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var req batchAddAgentMCPServersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	hasName := false
	for _, name := range req.Names {
		if strings.TrimSpace(name) != "" {
			hasName = true
			break
		}
	}
	if !hasName && len(req.KnowledgeBaseIDs) == 0 {
		http.Error(w, "names or knowledge_base_ids is required", http.StatusBadRequest)
		return
	}
	servers, err := h.mcp.ListServers(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	for _, id := range req.KnowledgeBaseIDs {
		if id < 1 {
			http.Error(w, "invalid knowledge base ID", http.StatusBadRequest)
			return
		}
		item, err := resolveKnowledgeBaseMCPConfig(r.Context(), id, servers)
		if err != nil {
			writeKnowledgeBaseError(w, err)
			return
		}
		servers[item.Name] = item.Config
		req.Names = append(req.Names, item.Name)
	}
	agents := h.agentEngine.Agents()
	current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{AdoptMCPServers: true})
	if err == nil {
		if current.Spec.MCPServers == nil {
			current.Spec.MCPServers = map[string]agentengine.MCPServerConfig{}
		}
		for _, rawName := range req.Names {
			name := strings.TrimSpace(rawName)
			raw, ok := servers[name]
			if !ok {
				err = fmt.Errorf("mcp server %q not found", name)
				break
			}
			config, ok := raw.(map[string]any)
			if !ok {
				err = fmt.Errorf("mcp server %q config must be an object", name)
				break
			}
			if availabilityErr := h.mcp.RequireServerAvailable(r.Context(), name, config); availabilityErr != nil {
				err = availabilityErr
				break
			}
			server, normalizeErr := agentMCPServerConfig(name, config)
			if normalizeErr != nil {
				err = normalizeErr
				break
			}
			if req.Enabled != nil {
				server["enabled"] = *req.Enabled
			}
			current.Spec.MCPServers[name] = server
		}
	}
	var updated agentengine.Agent
	if err == nil {
		updated, err = agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: current.Spec, FieldMask: []string{"mcp_servers"}, ResourceVersion: current.ResourceVersion})
	}
	if err != nil {
		writeAgentMCPServersMutationError(w, err)
		return
	}
	h.publishUpdatedAgentUser(serviceAgentFromEngine(updated))
	view := agent.MCPServersView{AgentID: updated.ID, RuntimeKind: updated.Status.RuntimeKind, Servers: serviceMCPServers(updated.Spec.MCPServers)}
	writeJSON(w, http.StatusOK, safeMCPViewForRequest(r, view))
}

func agentMCPServerConfig(name string, config map[string]any) (agentengine.MCPServerConfig, error) {
	normalized, err := mcpschema.NormalizeMCPServers(map[string]any{name: config})
	if err != nil {
		return nil, err
	}
	server, ok := normalized[name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("mcp server %q config must be an object", name)
	}
	delete(server, "description")
	return agentengine.MCPServerConfig(server), nil
}

func (h *Handler) handleBatchDeleteAgentMCPServers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	id := strings.TrimSpace(pathValue(r, "id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var req batchDeleteAgentMCPServersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if !hasMCPServerName(req.Names) {
		http.Error(w, "names is required", http.StatusBadRequest)
		return
	}
	agents := h.agentEngine.Agents()
	current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{AdoptMCPServers: true})
	if err == nil {
		for _, rawName := range req.Names {
			name := strings.TrimSpace(rawName)
			if _, ok := current.Spec.MCPServers[name]; !ok {
				err = fmt.Errorf("mcp server %q not found", name)
				break
			}
			delete(current.Spec.MCPServers, name)
		}
	}
	var updated agentengine.Agent
	if err == nil {
		updated, err = agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: current.Spec, FieldMask: []string{"mcp_servers"}, ResourceVersion: current.ResourceVersion})
	}
	if err != nil {
		writeAgentMCPServersMutationError(w, err)
		return
	}
	h.publishUpdatedAgentUser(serviceAgentFromEngine(updated))
	view := agent.MCPServersView{AgentID: updated.ID, RuntimeKind: updated.Status.RuntimeKind, Servers: serviceMCPServers(updated.Spec.MCPServers)}
	writeJSON(w, http.StatusOK, safeMCPViewForRequest(r, view))
}

func writeAgentMCPServersMutationError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	message := strings.ToLower(err.Error())
	if errors.Is(err, mcp.ErrServerUnavailable) {
		writeCodedAPIError(w, http.StatusConflict, "mcp_server_unavailable", err.Error())
		return
	}
	if strings.Contains(message, "not found") {
		status = http.StatusNotFound
	} else if strings.Contains(message, "mcp server") && strings.Contains(message, "config") {
		status = http.StatusBadGateway
	}
	http.Error(w, err.Error(), status)
}

func hasMCPServerName(names []string) bool {
	for _, name := range names {
		if strings.TrimSpace(name) != "" {
			return true
		}
	}
	return false
}
