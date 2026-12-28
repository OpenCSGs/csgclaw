package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"csgclaw/internal/apitypes"
	hub "csgclaw/internal/template"
	"csgclaw/internal/utils"
)

func (h *Handler) handleHubTemplateWorkspaceFileWrite(w http.ResponseWriter, r *http.Request, id string) {
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil || hubSvc == nil {
		http.Error(w, "hub service is not configured", http.StatusServiceUnavailable)
		return
	}
	var request struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	workspacePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if err := hubSvc.WriteWorkspaceFile(r.Context(), strings.TrimSpace(id), workspacePath, request.Content); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, hub.ErrRegistryNotWritable) {
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	file, err := hubSvc.ReadWorkspaceFile(r.Context(), strings.TrimSpace(id), workspacePath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, file)
}

func (h *Handler) presentHubTemplateDetail(ctx context.Context, hubSvc *hub.Service, item hub.Template) (apitypes.HubTemplate, error) {
	presented := presentHubTemplate(item)
	if hubSvc == nil || item.TemplateType != hub.TemplateTypeTeam || item.Team == nil {
		return presented, nil
	}
	workspace, err := hubSvc.FetchTeamWorkspace(ctx, item)
	if err != nil {
		return apitypes.HubTemplate{}, fmt.Errorf("load team template workspace: %w", err)
	}
	if workspace.Temporary && strings.TrimSpace(workspace.Path) != "" {
		defer func() { _ = os.RemoveAll(workspace.Path) }()
	}
	if presented.Team == nil {
		return presented, nil
	}
	for index := range presented.Team.Members {
		member := &presented.Team.Members[index]
		snapshot, err := hub.ReadAgentTemplateSnapshot(filepath.Join(workspace.Path, filepath.FromSlash(member.Path)))
		if err != nil {
			return apitypes.HubTemplate{}, fmt.Errorf("load team member %q: %w", member.ID, err)
		}
		member.Agent = &apitypes.HubTeamMemberAgentProfile{
			Avatar:         snapshot.Avatar,
			Description:    snapshot.Description,
			RuntimeKind:    bootstrapRuntimeKind(snapshot.RuntimeKind),
			Image:          snapshot.Image,
			ImageEnv:       append([]apitypes.ImageEnvContract(nil), snapshot.ImageEnv...),
			RuntimeOptions: utils.CloneAnyMap(snapshot.RuntimeOptions),
			ModelConfig:    snapshot.ModelConfig,
		}
	}
	return presented, nil
}

func (h *Handler) handleHubTemplateWorkspaceByID(w http.ResponseWriter, r *http.Request) {
	h.handleHubTemplateWorkspace(w, r, hubTemplateIDPathValue(r))
}

func (h *Handler) handleHubTemplateWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if hubSvc == nil {
		http.Error(w, "hub service is not configured", http.StatusServiceUnavailable)
		return
	}
	id = strings.TrimSpace(id)
	if id == "" {
		http.NotFound(w, r)
		return
	}
	listing, err := hubSvc.ListWorkspace(r.Context(), id, strings.TrimSpace(r.URL.Query().Get("path")))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "not found") {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (h *Handler) handleHubTemplateWorkspaceFile(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if hubSvc == nil {
		http.Error(w, "hub service is not configured", http.StatusServiceUnavailable)
		return
	}
	id = strings.TrimSpace(id)
	if id == "" {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	file, err := hubSvc.ReadWorkspaceFile(r.Context(), id, path)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, file)
}
