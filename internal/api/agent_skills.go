package api

import (
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
)

type batchAddAgentSkillsRequest struct {
	Names   []string `json:"names"`
	Replace bool     `json:"replace,omitempty"`
}

// handleAgentSkillHealth reports Agent skills whose metadata cannot be read,
// for every Agent, in one request. The overview list uses this batch summary
// instead of fanning out one skill-summaries request per Agent; the handler
// only forwards metadata anomalies, never full skill summaries.
func (h *Handler) handleAgentSkillHealth(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil {
		http.Error(w, "agent engine is not configured", http.StatusServiceUnavailable)
		return
	}
	health, err := h.agentEngine.Agents().SkillAnomalies(r.Context())
	if err != nil {
		writeAgentGetError(w, err)
		return
	}
	if health == nil {
		health = map[string][]agentengine.SkillAnomaly{}
	}
	writeJSON(w, http.StatusOK, health)
}

func (h *Handler) handleAgentSkillSummaries(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil {
		http.Error(w, "agent engine is not configured", http.StatusServiceUnavailable)
		return
	}
	query, err := parseResourceQuery(r)
	if err != nil {
		writeResourceQueryError(w, err)
		return
	}
	item, err := h.agentEngine.Agents().Get(r.Context(), pathValue(r, "id"), agentengine.AgentGetOptions{IncludeSkillSummaries: true, SkillQuery: query})
	if err != nil {
		if !writeResourceQueryError(w, err) {
			writeAgentGetError(w, err)
		}
		return
	}
	items := item.Status.SkillSummaries
	if items == nil {
		items = []agentengine.SkillSummary{}
	}
	w.Header().Set("ETag", strconv.Quote(item.ResourceVersion))
	if query != nil && item.Status.SkillPage != nil {
		writeJSON(w, http.StatusOK, resourcePage[agentengine.SkillSummary]{Items: items, Metadata: *item.Status.SkillPage})
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) handleAgentSkillsBatchAdd(w http.ResponseWriter, r *http.Request) {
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

	var req batchAddAgentSkillsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "decode request: "+err.Error(), http.StatusBadRequest)
		return
	}
	agents := h.agentEngine.Agents()
	current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{})
	if err != nil {
		writeAgentSkillsMutationError(w, err)
		return
	}
	var replacements []string
	for _, rawName := range req.Names {
		name := strings.TrimSpace(rawName)
		if slices.Contains(current.Spec.Skills, name) {
			if !req.Replace {
				writeAgentSkillsMutationError(w, fmt.Errorf("%w: %s", agent.ErrAgentSkillAlreadyExists, name))
				return
			}
		} else {
			current.Spec.Skills = append(current.Spec.Skills, name)
		}
		if req.Replace {
			replacements = append(replacements, name)
		}
	}
	if _, err := agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: current.Spec, FieldMask: []string{"skills"}, ResourceVersion: current.ResourceVersion, ReplaceSkills: replacements}); err != nil {
		writeAgentSkillsMutationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleAgentSkillDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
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
	agents := h.agentEngine.Agents()
	current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{})
	if err != nil {
		writeAgentSkillsMutationError(w, err)
		return
	}
	name := strings.TrimSpace(pathValue(r, "name"))
	index := slices.Index(current.Spec.Skills, name)
	if index < 0 {
		writeAgentSkillsMutationError(w, fmt.Errorf("%w: %s", os.ErrNotExist, name))
		return
	}
	current.Spec.Skills = slices.Delete(current.Spec.Skills, index, index+1)
	if _, err := agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: current.Spec, FieldMask: []string{"skills"}, ResourceVersion: current.ResourceVersion}); err != nil {
		writeAgentSkillsMutationError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeAgentSkillsMutationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, errAgentWorkspaceNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, agent.ErrAgentSkillAlreadyExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, agent.ErrAgentSkillInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		if strings.Contains(err.Error(), "not found") {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}
