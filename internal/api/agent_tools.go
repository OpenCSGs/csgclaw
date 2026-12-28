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
	RequiresAuthorization bool `json:"requires_authorization,omitempty"`
	Enabled               bool `json:"enabled"`
}

type agentToolsResponse struct {
	DriveID                     string           `json:"drive_id,omitempty"`
	FixedTools                  []string         `json:"fixed_tools,omitempty"`
	Tools                       []agentToolState `json:"tools"`
	ResourceVersion             string           `json:"resource_version"`
	RestartRequired             bool             `json:"restart_required"`
	RestartRetryAvailable       bool             `json:"restart_retry_available"`
	CanManageDesktopPermissions bool             `json:"can_manage_desktop_permissions,omitempty"`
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
	controls, driveID := h.agentToolControls(r, current.Status.RuntimeKind, current.Status.RuntimeID, current.Spec.Runtime.Options)
	if r.Method == http.MethodPut {
		var request struct {
			Authorize       string           `json:"authorize,omitempty"`
			DriveID         string           `json:"drive_id,omitempty"`
			States          map[string]*bool `json:"states"`
			ResourceVersion string           `json:"resource_version"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || len(request.States) == 0 || request.ResourceVersion == "" {
			writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Tool states and resource version are required")
			return
		}
		for id, value := range request.States {
			if value != nil && *value && requiresToolAuthorization(id) && !agentruntime.ToolEnabled(current.Spec.Runtime.Options, id) {
				if len(request.States) != 1 || request.Authorize != id || (!isDriveTool(id) && !h.userWorkspaceAccessAllowed(r)) {
					writeCodedAPIError(w, http.StatusForbidden, "tool_authorization_required", "Enable this tool separately with explicit user authorization")
					return
				}
			}
			if isDriveTool(id) && (driveID == "" || request.DriveID != driveID) {
				writeCodedAPIError(w, http.StatusConflict, "drive_account_changed", "Refresh the tool settings for the current Drive account")
				return
			}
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
		controls, driveID = h.agentToolControls(r, current.Status.RuntimeKind, current.Status.RuntimeID, current.Spec.Runtime.Options)
		if h.apps != nil {
			h.registerAppPlatformTools(current.ID)
		}
		h.publishUpdatedAgentUser(serviceAgentFromEngine(current))
	}

	response := agentToolsResponse{
		DriveID:         driveID,
		Tools:           make([]agentToolState, 0, len(controls)),
		ResourceVersion: current.ResourceVersion,
		RestartRequired: current.Status.Model.EnvRestartRequired,
		RestartRetryAvailable: current.Status.Model.EnvRestartRequired && current.Status.Model.ProfileComplete &&
			current.Spec.DesiredState == agentengine.AgentDesiredStateRunning,
	}
	if current.Status.RuntimeKind == agents.RuntimeKindCodex {
		response.FixedTools = []string{"request_user_input"}
	}
	for _, control := range controls {
		response.Tools = append(response.Tools, agentToolState{ToolControl: control, Enabled: agentruntime.ToolEnabled(current.Spec.Runtime.Options, control.ID), RequiresAuthorization: requiresToolAuthorization(control.ID)})
		if control.ID == computerUseToolName {
			response.CanManageDesktopPermissions = h.canManageDesktopPermissions(r)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func requiresToolAuthorization(id string) bool {
	return id == driveDelete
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

func (h *Handler) agentToolControls(r *http.Request, kind, runtimeID string, options map[string]any) ([]agentruntime.ToolControl, string) {
	controls := h.agentRuntime.ToolControls(kind, runtimeID)
	driveID := ""
	readOnly := readOnlyRuntime(kind, options)
	if h.computerUse() != nil && !readOnly {
		controls = append(controls, agentruntime.ToolControl{ID: computerUseToolName, Group: agentruntime.PlatformTools})
	}
	if kind == agents.RuntimeKindCodex || kind == agents.RuntimeKindDSH {
		controls = append(controls, agentruntime.ToolControl{ID: browserToolControl, Group: "browser"})
	}
	if (kind == agents.RuntimeKindCodex || kind == agents.RuntimeKindDSH) && h.driveRequestAllowed(r) {
		driveID = currentPersonalDriveID()
	}
	if driveID != "" {
		for _, tool := range driveTools {
			if tool.readOnly || !readOnly {
				controls = append(controls, agentruntime.ToolControl{ID: tool.name, Group: agentruntime.PlatformTools})
			}
		}
	}
	return controls, driveID
}
