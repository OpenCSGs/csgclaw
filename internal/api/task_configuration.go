package api

import (
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/llm"
	"csgclaw/internal/taskconfig"
	"fmt"
	"net/http"
	"strings"
)

type taskModelService interface {
	ValidateTaskConfiguration(string, taskconfig.Config) (taskconfig.Config, error)
	ResolvedTaskProfile(string, taskconfig.Config) (agent.AgentProfile, error)
}

func (h *Handler) taskAgent(members []string) (agent.Agent, error) {
	if h.svc != nil {
		for _, id := range members {
			target := h.participantBridgeTargetForRoomMember(id)
			for _, alias := range target.aliases {
				if got, ok := h.svc.Agent(alias); ok {
					return got, nil
				}
			}
			if got, ok := h.svc.Agent(id); ok {
				return got, nil
			}
		}
	}
	return agent.Agent{}, fmt.Errorf("task agent is unavailable")
}

func (h *Handler) validateTaskConfiguration(r *http.Request, room apitypes.Room, configuration *taskconfig.Config) (*taskconfig.Config, error) {
	var cfg taskconfig.Config
	if configuration != nil {
		cfg = *configuration
	}
	var got agent.Agent
	var err error
	if room.IsDirect {
		got, err = h.taskAgent(room.Members)
		if err != nil {
			if configuration == nil {
				return nil, nil
			}
			return nil, err
		}
		if room.ScionRepository == "" && cfg.WorkspaceDir == "" && cfg.DriveID == "" && room.Configuration == nil && h.workspace != nil {
			if configuration == nil && got.RuntimeOptions["local_workspace_dir"] == nil {
				return nil, nil
			}
			cfg.WorkspaceDir, err = h.configuredAgentWorkspace(got.ID, got.RuntimeOptions)
			if err != nil {
				return nil, err
			}
		}
	}
	if cfg.ScionRepository != "" {
		if room.ScionRepository != "" {
			return nil, fmt.Errorf("a session Scion repository cannot be combined with a Scion room workspace")
		}
		cfg.ScionRepository = scionTaskRepository(cfg.ScionRepository)
		if !room.IsDirect || cfg.ScionRepository == "" {
			return nil, fmt.Errorf("a valid CSGScion repository URL requires a direct task")
		}
		cfg.ScionRepository = scionOrigin + "/" + cfg.ScionRepository
	}
	selectedPath := cfg.WorkspaceDir
	dir, err := agent.ResolveTaskDriveContext(r.Context(), cfg, h.driveRequestAllowed(r))
	if err != nil {
		return nil, err
	}
	if room.ScionRepository != "" && dir.DriveID() != "" {
		return nil, fmt.Errorf("Scion tasks require a local working directory")
	}
	cfg.WorkspaceDir, cfg.DriveID = dir.Path, dir.DriveID()
	if configuration == nil && cfg.DriveID == "" {
		return nil, nil
	}
	if saved := room.Configuration; saved != nil {
		if saved.DriveID != "" && !dir.MatchesDriveID(saved.DriveID) {
			return nil, fmt.Errorf("cloud drive is locked; start a new task")
		}
		if selectedPath != saved.WorkspaceDir && cfg.WorkspaceDir != saved.WorkspaceDir {
			return nil, fmt.Errorf("working directory is locked; start a new task")
		}
	}
	if cfg.DriveID != "" {
		if h.workspace == nil {
			return nil, fmt.Errorf("workspace service is unavailable")
		}
		cfg.WorkspaceDir, err = h.workspace.OpenTaskDirectory(r.Context(), dir)
		if err != nil {
			return nil, err
		}
		// Keep the immutable binding of a legacy room; its path is checked on every access.
		if room.Configuration != nil {
			cfg.DriveID = room.Configuration.DriveID
			cfg.WorkspaceDir = room.Configuration.WorkspaceDir
		}
	}
	if !room.IsDirect {
		return validateCollaborationConfiguration(room, &cfg)
	}
	models, ok := h.agentModels.(taskModelService)
	if !ok {
		return nil, fmt.Errorf("session configuration is unavailable")
	}
	cfg, err = models.ValidateTaskConfiguration(got.ID, cfg)
	return &cfg, err
}

func (h *Handler) taskLLMContext(w http.ResponseWriter, r *http.Request, agentID string) (*http.Request, bool) {
	roomID := strings.TrimSpace(pathValue(r, "task_id"))
	if roomID == "" {
		return r, true
	}
	if h.im == nil {
		http.NotFound(w, r)
		return r, false
	}
	room, ok := h.im.Room(roomID)
	if !ok || room.Configuration == nil {
		http.NotFound(w, r)
		return r, false
	}
	authorized := false
	for _, member := range room.Members {
		if h.participantBridgeTargetForRoomMember(member).matches(agentID) {
			authorized = true
			break
		}
	}
	if !authorized {
		http.Error(w, "agent is not a member of this task", http.StatusForbidden)
		return r, false
	}
	models, ok := h.agentModels.(taskModelService)
	if !ok {
		http.Error(w, "session configuration is unavailable", http.StatusServiceUnavailable)
		return r, false
	}
	profile, err := models.ResolvedTaskProfile(agentID, *room.Configuration)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return r, false
	}
	return r.WithContext(llm.WithTaskProfile(r.Context(), profile)), true
}
