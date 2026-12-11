package api

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/agents"
	agentruntime "csgclaw/internal/runtime"
)

type agentToolState struct {
	agentruntime.ToolControl
	Enabled bool `json:"enabled"`
}

type agentToolsResponse struct {
	Tools                 []agentToolState `json:"tools"`
	ResourceVersion       string           `json:"resource_version"`
	RestartRequired       bool             `json:"restart_required"`
	RestartRetryAvailable bool             `json:"restart_retry_available"`
}

func (h *Handler) handleAgentTools(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil || h.agentRuntime == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "agent_unavailable", "Agent service is unavailable")
		return
	}
	service := h.agentEngine.Agents()
	current, err := service.Get(r.Context(), pathValue(r, "id"), agentengine.AgentGetOptions{})
	if err != nil {
		writeAgentGetError(w, err)
		return
	}
	controls := h.agentRuntime.ToolControls(current.Status.RuntimeKind, current.Status.RuntimeID)
	if r.Method == http.MethodPut {
		var request struct {
			States          map[string]*bool `json:"states"`
			ResourceVersion string           `json:"resource_version"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || len(request.States) == 0 || request.ResourceVersion == "" {
			writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Tool states and resource version are required")
			return
		}
		options, ok := updateAgentToolOptions(current.Spec.Runtime.Options, controls, request.States)
		if !ok {
			writeCodedAPIError(w, http.StatusUnprocessableEntity, "runtime_capability_unsupported", "Runtime does not support the requested tool control")
			return
		}
		current.Spec.Runtime.Options = options
		current, err = service.Update(r.Context(), current.ID, agentengine.AgentUpdateRequest{
			Spec:            current.Spec,
			FieldMask:       []string{"runtime.tool_states"},
			ResourceVersion: request.ResourceVersion,
		})
		if err != nil {
			if errors.Is(err, agents.ErrAgentResourceVersionConflict) {
				writeCodedAPIError(w, http.StatusConflict, "resource_version_conflict", err.Error())
			} else {
				writeCodedAPIError(w, http.StatusInternalServerError, "runtime_config_apply_failed", err.Error())
			}
			return
		}
		controls = h.agentRuntime.ToolControls(current.Status.RuntimeKind, current.Status.RuntimeID)
		h.publishUpdatedAgentUser(serviceAgentFromEngine(current))
	}

	response := agentToolsResponse{
		Tools:           make([]agentToolState, 0, len(controls)),
		ResourceVersion: current.ResourceVersion,
		RestartRequired: current.Status.Model.EnvRestartRequired,
		RestartRetryAvailable: current.Status.Model.EnvRestartRequired && current.Status.Model.ProfileComplete &&
			current.Spec.DesiredState == agentengine.AgentDesiredStateRunning,
	}
	for _, control := range controls {
		response.Tools = append(response.Tools, agentToolState{ToolControl: control, Enabled: agentruntime.ToolEnabled(current.Spec.Runtime.Options, control.ID)})
	}
	writeJSON(w, http.StatusOK, response)
}

func updateAgentToolOptions(options map[string]any, controls []agentruntime.ToolControl, requested map[string]*bool) (map[string]any, bool) {
	allowed := make(map[string]bool, len(controls))
	for _, control := range controls {
		allowed[control.ID] = true
	}
	states := make(map[string]any)
	stored, _ := options[agentruntime.ToolStatesOption].(map[string]any)
	maps.Copy(states, stored)
	for id, enabled := range requested {
		if !allowed[id] || enabled == nil {
			return nil, false
		}
		if *enabled {
			delete(states, id)
		} else {
			states[id] = false
		}
	}
	next := make(map[string]any)
	maps.Copy(next, options)
	if len(states) == 0 {
		delete(next, agentruntime.ToolStatesOption)
	} else {
		next[agentruntime.ToolStatesOption] = states
	}
	return next, true
}
