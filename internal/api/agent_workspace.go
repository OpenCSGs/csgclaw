package api

import (
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/utils/filebrowse"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentworkspace"
	"csgclaw/internal/apitypes"
)

var (
	errWorkspaceUnauthorized  = errors.New("workspace access requires authentication")
	errAgentWorkspaceNotFound = errors.New("agent not found")
	errDraftDirectoryDenied   = errors.New("draft workspace selection requires local or management access")
)

var workspaceOriginProtection = http.NewCrossOriginProtection()

func (h *Handler) userWorkspaceAccessAllowed(r *http.Request) bool {
	return !workspaceAgentRequest(r) && h.validateServerAccessToken(r.Header.Get("Authorization")) && workspaceOriginProtection.Check(r) == nil
}

func (h *Handler) workspaceAccessAllowed(r *http.Request) bool {
	return appRequestAgentID(r) != "" || h.validateServerAccessToken(r.Header.Get("Authorization"))
}

// Resolve an authorized root once for each listing, preview or local open.
func (h *Handler) workspaceHandler(resolve func(*http.Request, string) (string, error), serve func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if h.svc == nil || h.workspace == nil {
			http.Error(w, "agent workspace service is unavailable", http.StatusServiceUnavailable)
			return
		}
		id := strings.TrimSpace(pathValue(r, "id"))
		if id == "" {
			http.NotFound(w, r)
			return
		}
		root, err := resolve(r, id)
		if err != nil {
			writeAgentWorkspaceError(w, err)
			return
		}
		serve(w, r, root)
	}
}

func (h *Handler) handleAgentWorkspaceListing(w http.ResponseWriter, r *http.Request, root string) {
	list := agentworkspace.List
	if r.URL.Query().Get("depth") == "1" {
		list = agentworkspace.ListDirectory
	}
	listing, err := list(root, r.URL.Query().Get("path"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	absolutePath, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(listing.Path)))
	if err != nil {
		writeAgentWorkspaceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		apitypes.WorkspaceListing
		AbsolutePath string                `json:"absolute_path"`
		OpenTargets  []workspaceOpenTarget `json:"open_targets"`
	}{listing, absolutePath, h.workspaceOpenTargets(r, absolutePath, true)})
}

func (h *Handler) handleAgentWorkspaceFileRead(w http.ResponseWriter, r *http.Request, root string) {
	file, err := agentworkspace.ReadFile(root, r.URL.Query().Get("path"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (h *Handler) configuredAgentWorkspace(agentID string, options map[string]any) (string, error) {
	if h.workspace == nil {
		return "", errors.New("agent workspace service is unavailable")
	}
	return h.workspace.ConfiguredWorkspaceRoot(agentID, options)
}

// MigrateSessionWorkspaces binds historical attachment IDs to their existing
// file in the owning agent's configured workspace before HTTP serves downloads.
func (h *Handler) MigrateSessionWorkspaces() error {
	if h.im == nil || h.svc == nil {
		return nil
	}
	return h.im.MigrateSessionWorkspaces(h.agentWorkspaceRoot)
}

func (h *Handler) agentWorkspaceRoot(id string) (string, error) {
	item, ok := h.svc.Agent(id)
	if !ok {
		return "", errAgentWorkspaceNotFound
	}
	return h.configuredAgentWorkspace(item.ID, item.RuntimeOptions)
}

// Room configuration locks the same root used by task execution, preview, and sharing.
func (h *Handler) conversationWorkspaceConfig(agentID, roomID string) (taskconfig.Config, error) {
	if h.svc == nil || h.workspace == nil {
		return taskconfig.Config{}, errors.New("agent workspace service is unavailable")
	}
	root, err := h.agentWorkspaceRoot(agentID)
	cfg := taskconfig.Config{WorkspaceDir: root}
	if err != nil || roomID == "" {
		return cfg, err
	}
	if h.im == nil {
		return cfg, errors.New("conversation is unavailable")
	}
	room, ok := h.im.Room(roomID)
	if !ok {
		return cfg, errors.New("conversation is unavailable")
	}
	for _, id := range room.Members {
		if h.participantBridgeTargetForRoomMember(id).matches(agentID) {
			if room.Configuration != nil && (room.Configuration.WorkspaceDir != "" || room.Configuration.DriveID != "") {
				return *room.Configuration, nil
			}
			return cfg, nil
		}
	}
	return cfg, errors.New("agent is not a conversation member")
}

// A saved room always selects its bound directory. A draft may select a
// Drive directory or, with local management access, another local directory.
func (h *Handler) workspaceDirectory(r *http.Request, agentID, roomID, draft string) (agent.TaskDirectory, error) {
	cfg, err := h.conversationWorkspaceConfig(agentID, roomID)
	if err != nil {
		return agent.TaskDirectory{}, err
	}
	custom := roomID == "" && draft != ""
	if custom {
		if !filepath.IsAbs(draft) {
			return agent.TaskDirectory{}, errors.New("working directory must be absolute")
		}
		cfg.WorkspaceDir = filepath.Clean(draft)
	}
	dir, err := agent.ResolveTaskDrive(cfg, h.driveRequestAllowed(r))
	if err != nil || dir.DriveID() != "" {
		return dir, err
	}
	if !h.workspaceAccessAllowed(r) {
		return agent.TaskDirectory{}, errWorkspaceUnauthorized
	}
	if custom && (!h.localManagementRequestAllowed(r) || workspaceOriginProtection.Check(r) != nil) {
		return agent.TaskDirectory{}, errDraftDirectoryDenied
	}
	return dir, nil
}

func (h *Handler) requestWorkspaceRoot(r *http.Request, agentID string) (string, error) {
	query := r.URL.Query()
	dir, err := h.workspaceDirectory(r, agentID, strings.TrimSpace(query.Get("room_id")), strings.TrimSpace(query.Get("dir")))
	if err != nil {
		return "", err
	}
	return h.workspace.OpenTaskDirectory(r.Context(), dir)
}

func (h *Handler) agentSkillsRoot(r *http.Request, id string) (string, error) {
	if !h.workspaceAccessAllowed(r) {
		return "", errWorkspaceUnauthorized
	}
	item, ok := h.svc.Agent(id)
	if !ok {
		return "", errAgentWorkspaceNotFound
	}
	return h.workspace.SkillsRoot(item.Name)
}

func writeAgentWorkspaceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errWorkspaceUnauthorized), errors.Is(err, agent.ErrDriveSelectionDenied):
		w.Header().Set("WWW-Authenticate", `Bearer realm="csgclaw"`)
		writeCodedAPIError(w, http.StatusUnauthorized, "workspace_unauthorized", "Workspace access requires authentication")
	case errors.Is(err, errAgentWorkspaceNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

// handleAgentWorkspaceContent streams bytes without converting media into JSON.
func (h *Handler) handleAgentWorkspaceContent(w http.ResponseWriter, r *http.Request, root string) {
	file, err := filebrowse.OpenFile(root, r.URL.Query().Get("path"))
	if err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "workspace_file_unavailable", "Workspace file is unavailable")
		return
	}
	defer file.Close()
	if err := filebrowse.ServeContent(w, r, file); err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "workspace_file_unavailable", "Workspace file is unavailable")
	}
}
