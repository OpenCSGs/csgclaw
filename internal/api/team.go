package api

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/mcp"
	"csgclaw/internal/participant"
	"csgclaw/internal/team"
	hub "csgclaw/internal/template"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"csgclaw/internal/identity"
	"github.com/google/uuid"
)

func (h *Handler) handleListTeams(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	teams := svc.ListTeams()
	if agentID := appRequestAgentID(r); agentID != "" {
		if h.agentPlatformManager(agentID) {
			if _, direct := h.activeManagerDirectWork(agentID); direct {
				writeJSON(w, http.StatusOK, apiTeamsWithPresenter(teams, h.newTeamIdentityPresenter()))
				return
			}
		}
		visible := teams[:0]
		for _, meta := range teams {
			if _, err := h.appTaskTeam(agentID, meta.ID, false); err == nil {
				visible = append(visible, meta)
			}
		}
		teams = visible
	}
	writeJSON(w, http.StatusOK, apiTeamsWithPresenter(teams, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleCreateTeam(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}

	var req apitypes.CreateTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.TemplateID) != "" {
		if appRequestAgentID(r) != "" {
			writeCodedAPIError(w, http.StatusForbidden, "agent_access_denied", "Creating from a team template requires a user request")
			return
		}
		created, err := h.createTeamFromTemplate(r, req)
		if err != nil {
			writeTeamError(w, err)
			return
		}
		resp := apiTeamWithPresenter(created.team, h.newTeamIdentityPresenter())
		if len(created.skipped) > 0 {
			writeJSON(w, http.StatusCreated, struct {
				apitypes.Team
				SkippedResourcesByMember []teamTemplateMemberSkippedResources `json:"skipped_resources_by_member,omitempty"`
			}{Team: resp, SkippedResourcesByMember: created.skipped})
		} else {
			writeJSON(w, http.StatusCreated, resp)
		}
		if !created.team.Replayed {
			h.publishTeamEvent(im.EventTypeTeamCreated, resp)
		}
		return
	}
	leadAgentID, memberAgentIDs, err := h.resolveCreateTeamAgents(req)
	if err != nil {
		writeTeamError(w, err)
		return
	}
	created, err := svc.CreateTeamWithMembers(team.CreateTeamWithMembersInput{
		RequestID:          req.RequestID,
		Title:              strings.TrimSpace(req.Title),
		Description:        strings.TrimSpace(req.Description),
		CollaborationGuide: req.CollaborationGuide,
		LeadAgentID:        leadAgentID,
		MemberAgentIDs:     memberAgentIDs,
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	resp := apiTeamWithPresenter(created, h.newTeamIdentityPresenter())
	if !created.Replayed {
		h.publishTeamEvent(im.EventTypeTeamCreated, resp)
	}
	writeJSON(w, http.StatusCreated, resp)
}

type teamTemplateMemberSkippedResources struct {
	MemberID   string                        `json:"member_id"`
	MemberName string                        `json:"member_name"`
	Resources  []mcp.SkippedTemplateResource `json:"resources"`
}

type teamTemplateCreateResult struct {
	team    team.TeamMeta
	skipped []teamTemplateMemberSkippedResources
}

func (h *Handler) createTeamFromTemplate(r *http.Request, req apitypes.CreateTeamRequest) (teamTemplateCreateResult, error) {
	if h.agentEngine == nil || h.teamSvc == nil || h.participant == nil || h.im == nil {
		return teamTemplateCreateResult{}, fmt.Errorf("team template creation is unavailable")
	}
	if len(strings.TrimSpace(req.RequestID)) > 128 {
		return teamTemplateCreateResult{}, fmt.Errorf("request_id too long")
	}
	h.teamTemplateCreateMu.Lock()
	defer h.teamTemplateCreateMu.Unlock()
	requestScope := "team-template:" + strings.TrimSpace(req.TemplateID)
	if previous, ok := h.teamSvc.FindCreateRequest(requestScope, req.RequestID); ok {
		if title := strings.TrimSpace(req.Title); title != "" && title != previous.Title {
			return teamTemplateCreateResult{}, fmt.Errorf("team creation request already used with different team data")
		}
		if description := strings.TrimSpace(req.Description); description != "" && description != previous.Description {
			return teamTemplateCreateResult{}, fmt.Errorf("team creation request already used with different team data")
		}
		return teamTemplateCreateResult{team: previous, skipped: apiSkippedResources(previous.CreateSkippedResourcesByMember)}, nil
	}
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil || hubSvc == nil {
		if err == nil {
			err = fmt.Errorf("hub template service is not configured")
		}
		return teamTemplateCreateResult{}, err
	}
	item, err := hubSvc.Get(r.Context(), strings.TrimSpace(req.TemplateID))
	if err != nil {
		return teamTemplateCreateResult{}, err
	}
	if (req.ExpectedTemplateUID != "" && req.ExpectedTemplateUID != item.UID) ||
		(req.ExpectedRevision != nil && *req.ExpectedRevision != item.Revision) ||
		(req.ExpectedUpdatedAt != nil && !req.ExpectedUpdatedAt.Equal(item.UpdatedAt)) {
		return teamTemplateCreateResult{}, hub.ErrTemplateVersionChanged
	}
	if item.TemplateType != hub.TemplateTypeTeam || item.Team == nil {
		return teamTemplateCreateResult{}, fmt.Errorf("template %q is not a team template", req.TemplateID)
	}
	workspace, err := hubSvc.FetchTeamWorkspace(r.Context(), item)
	if err != nil {
		return teamTemplateCreateResult{}, err
	}
	if workspace.Temporary && strings.TrimSpace(workspace.Path) != "" {
		defer func() { _ = os.RemoveAll(workspace.Path) }()
	}
	ctx := agentengine.WithLocalTemplateService(r.Context(), hubSvc)
	agents := h.agentEngine.Agents()
	createdIDs := make([]string, 0, len(item.Team.Members))
	createdParticipants := make(map[string]string, len(item.Team.Members))
	var skippedByMember []teamTemplateMemberSkippedResources
	cleanupCreated := func() error {
		var cleanupErr error
		cleanupCtx := context.WithoutCancel(r.Context())
		for index := len(createdIDs) - 1; index >= 0; index-- {
			id := createdIDs[index]
			if _, err := agents.SetArchived(cleanupCtx, id, true); err != nil {
				current, getErr := agents.Get(cleanupCtx, id, agentengine.AgentGetOptions{})
				if getErr != nil || current.ArchivedAt == nil {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("archive team member %q during rollback: %w", id, errors.Join(err, getErr)))
					continue
				}
			}
			var err error
			if participantID := createdParticipants[id]; participantID != "" {
				_, _, err = h.participant.Delete(cleanupCtx, participant.ChannelCSGClaw, participantID, participant.DeleteOptions{DeleteAgent: participant.DeleteAgentIfUnreferenced})
			} else {
				err = agents.Delete(cleanupCtx, id)
			}
			if err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("delete team member %q during rollback: %w", id, err))
			}
		}
		return cleanupErr
	}
	memberIDs := make(map[string]string, len(item.Team.Members))
	for _, member := range item.Team.Members {
		memberRoot := filepath.Join(workspace.Path, filepath.FromSlash(member.Path))
		spec, err := hub.ReadAgentTemplateSnapshot(memberRoot)
		if err != nil {
			return teamTemplateCreateResult{}, errors.Join(err, cleanupCreated())
		}
		suffix := uuid.NewString()[:8]
		name := "team-member-" + suffix
		spec.ID = name
		spec.Name = name
		spec.DisplayName = member.Name
		spec.Registry = "local"
		saved, err := hubSvc.Publish(r.Context(), spec)
		if err != nil {
			return teamTemplateCreateResult{}, errors.Join(err, cleanupCreated())
		}
		original := []rune(member.Name)
		prefix := strings.TrimSpace(string(original[:min(len(original), identity.MaxMentionNameRunes-len(suffix)-1)]))
		memberName := prefix + "-" + suffix
		create := engineCreateRequest(agent.CreateRequest{Spec: agent.CreateAgentSpec{
			Name: memberName, Description: spec.Description, Role: agent.RoleWorker,
			RuntimeKind: spec.RuntimeKind, FromTemplate: saved.ID,
		}})
		create.ActorID = h.agentMutationActor(r)
		memberSkipped := []mcp.SkippedTemplateResource{}
		createCtx := agentengine.WithTemplateMCPAvailability(ctx, h.mcp, &memberSkipped)
		created, err := agents.Create(createCtx, create)
		_ = hubSvc.Delete(context.WithoutCancel(ctx), saved.ID)
		if err != nil {
			return teamTemplateCreateResult{}, errors.Join(err, cleanupCreated())
		}
		createdIDs = append(createdIDs, created.ID)
		binding, _, err := h.participant.CreateWithStatus(createCtx, participant.CreateRequest{
			Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, Name: memberName,
			AgentBinding: participant.AgentBindingSpec{Mode: participant.BindingModeReuse, AgentID: created.ID},
		})
		if binding.ID != "" {
			createdParticipants[created.ID] = binding.ID
		}
		if err != nil {
			return teamTemplateCreateResult{}, errors.Join(err, cleanupCreated())
		}
		if len(memberSkipped) > 0 {
			skippedByMember = append(skippedByMember, teamTemplateMemberSkippedResources{
				MemberID: member.ID, MemberName: member.Name, Resources: memberSkipped,
			})
		}
		memberIDs[member.ID] = created.ID
	}
	leadAgentID := memberIDs[item.Team.LeadMemberID]
	if leadAgentID == "" {
		return teamTemplateCreateResult{}, errors.Join(fmt.Errorf("team template lead member is missing"), cleanupCreated())
	}
	workerIDs := make([]string, 0, len(createdIDs)-1)
	for _, createdID := range createdIDs {
		if createdID != leadAgentID {
			workerIDs = append(workerIDs, createdID)
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = item.Team.Title
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = item.Team.Description
	}
	created, err := h.teamSvc.CreateTeam(team.CreateTeamInput{
		RequestID: req.RequestID, RequestScope: requestScope, Title: title, Description: description,
		CollaborationGuide: item.Team.CollaborationGuide, LeadAgentID: leadAgentID, MemberAgentIDs: workerIDs,
		CreateSkippedResourcesByMember: teamSkippedResources(skippedByMember),
	})
	if err != nil {
		return teamTemplateCreateResult{}, errors.Join(err, cleanupCreated())
	}
	return teamTemplateCreateResult{team: created, skipped: apiSkippedResources(created.CreateSkippedResourcesByMember)}, nil
}

func teamSkippedResources(values []teamTemplateMemberSkippedResources) []team.TeamSkippedResourcesByMember {
	if len(values) == 0 {
		return nil
	}
	out := make([]team.TeamSkippedResourcesByMember, len(values))
	for i, value := range values {
		out[i] = team.TeamSkippedResourcesByMember{MemberID: value.MemberID, MemberName: value.MemberName}
		for _, resource := range value.Resources {
			out[i].Resources = append(out[i].Resources, team.TeamSkippedResource{Type: resource.Type, Name: resource.Name})
		}
	}
	return out
}

func apiSkippedResources(values []team.TeamSkippedResourcesByMember) []teamTemplateMemberSkippedResources {
	if len(values) == 0 {
		return nil
	}
	out := make([]teamTemplateMemberSkippedResources, len(values))
	for i, value := range values {
		out[i] = teamTemplateMemberSkippedResources{MemberID: value.MemberID, MemberName: value.MemberName}
		for _, resource := range value.Resources {
			out[i].Resources = append(out[i].Resources, mcp.SkippedTemplateResource{Type: resource.Type, Name: resource.Name})
		}
	}
	return out
}

func (h *Handler) resolveCreateTeamAgents(req apitypes.CreateTeamRequest) (string, []string, error) {
	leadAgentID := strings.TrimSpace(req.LeadAgentID)
	if leadAgentID == "" && strings.TrimSpace(req.LeadParticipantID) != "" {
		resolved, err := h.resolveCreateTeamParticipantID("lead_participant_id", req.LeadParticipantID)
		if err != nil {
			return "", nil, err
		}
		leadAgentID = resolved
	}
	if leadAgentID != "" {
		leadAgentID = agent.CanonicalID(leadAgentID)
	}

	memberAgentIDs := req.MemberAgentIDs
	if len(req.MemberAgentIDs) > 0 {
		memberAgentIDs = canonicalAgentIDs(req.MemberAgentIDs)
	} else if len(req.MemberParticipantIDs) > 0 {
		memberAgentIDs = make([]string, 0, len(req.MemberParticipantIDs))
		for _, participantID := range req.MemberParticipantIDs {
			resolved, err := h.resolveCreateTeamParticipantID("member_participant_ids", participantID)
			if err != nil {
				return "", nil, err
			}
			if strings.TrimSpace(resolved) == "" {
				continue
			}
			memberAgentIDs = append(memberAgentIDs, agent.CanonicalID(resolved))
		}
	}

	for _, id := range append([]string{leadAgentID}, memberAgentIDs...) {
		if h.agentLifecycleState(id) == "archived" {
			return "", nil, fmt.Errorf("archived agent cannot join a team")
		}
	}
	return leadAgentID, memberAgentIDs, nil
}

func canonicalAgentIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" {
			out = append(out, agent.CanonicalID(id))
		}
	}
	return out
}

func (h *Handler) resolveCreateTeamParticipantID(field, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil
	}
	if id == agent.ManagerParticipantID || id == agent.ManagerName || id == "u-manager" || id == im.ManagerUserID {
		return agent.ManagerUserID, nil
	}
	if h != nil && h.participant != nil {
		if item, ok := h.participant.Get(participant.ChannelCSGClaw, id); ok {
			if agentID := strings.TrimSpace(item.AgentID); agentID != "" {
				return agentID, nil
			}
		}
	}
	if strings.HasPrefix(id, "u-") {
		return id, nil
	}
	return "u-" + id, nil
}

func (h *Handler) handleGetTeam(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	item, found := svc.GetTeam(pathValue(r, "team_id"))
	if !found {
		http.Error(w, team.ErrTeamNotFound.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, apiTeamWithPresenter(item, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleUpdateTeam(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}

	var req apitypes.PatchTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	leadAgentID := strings.TrimSpace(req.LeadAgentID)
	if leadAgentID != "" {
		leadAgentID = agent.CanonicalID(leadAgentID)
	}
	memberAgentIDs := req.MemberAgentIDs
	if memberAgentIDs != nil {
		memberAgentIDs = canonicalAgentIDs(memberAgentIDs)
	}

	current, _ := svc.GetTeam(pathValue(r, "team_id"))
	if leadAgentID != "" && leadAgentID != current.LeadAgentID && h.agentLifecycleState(leadAgentID) == "archived" {
		http.Error(w, "archived agent cannot join a team", http.StatusConflict)
		return
	}
	if req.MemberAgentIDs != nil {
		for _, id := range memberAgentIDs {
			if h.agentLifecycleState(id) == "archived" && !slices.Contains(current.MemberAgentIDs, id) {
				http.Error(w, "archived agent cannot join a team", http.StatusConflict)
				return
			}
		}
		// Hidden archived members are retained when editing the visible roster.
		for _, id := range current.MemberAgentIDs {
			if h.agentLifecycleState(id) == "archived" && !slices.Contains(memberAgentIDs, id) {
				memberAgentIDs = append(memberAgentIDs, id)
			}
		}
	}
	updated, err := svc.UpdateTeam(team.UpdateTeamInput{
		TeamID:             pathValue(r, "team_id"),
		Title:              strings.TrimSpace(req.Title),
		Description:        req.Description,
		CollaborationGuide: req.CollaborationGuide,
		LeadAgentID:        leadAgentID,
		MemberAgentIDs:     memberAgentIDs,
		SetMemberAgentIDs:  req.MemberAgentIDs != nil,
		Status:             strings.TrimSpace(req.Status),
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	resp := apiTeamWithPresenter(updated, h.newTeamIdentityPresenter())
	h.publishTeamEvent(im.EventTypeTeamUpdated, resp)
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleDeleteTeam(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	teamID := pathValue(r, "team_id")
	deleted, _ := svc.GetTeam(teamID)
	if err := svc.DeleteTeam(teamID); err != nil {
		writeTeamError(w, err)
		return
	}
	h.publishTeamEvent(im.EventTypeTeamDeleted, apiTeamWithPresenter(deleted, h.newTeamIdentityPresenter()))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) teamTaskForRequest(teamID, taskID string) (team.TeamMeta, team.TeamTask, error) {
	if h == nil || h.teamSvc == nil {
		return team.TeamMeta{}, team.TeamTask{}, fmt.Errorf("team service is not configured")
	}
	meta, found := h.teamSvc.GetTeam(teamID)
	if !found {
		return team.TeamMeta{}, team.TeamTask{}, team.ErrTeamNotFound
	}
	task, found := h.teamSvc.GetTask(teamID, taskID)
	if !found {
		return team.TeamMeta{}, team.TeamTask{}, team.ErrTaskNotFound
	}
	return meta, task, nil
}

func (h *Handler) handleListTeamTasks(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	if !h.ensureTeamExists(w, svc, pathValue(r, "team_id")) {
		return
	}
	writeJSON(w, http.StatusOK, apiTasks(svc.ListTasks(pathValue(r, "team_id")), h.newTeamIdentityPresenter()))
}

func (h *Handler) handleListGlobalTasks(w http.ResponseWriter, r *http.Request) {
	if h == nil || (h.teamSvc == nil && h.agentTaskSvc == nil && h.roomTaskSvc == nil) {
		http.Error(w, "task service is not configured", http.StatusServiceUnavailable)
		return
	}
	presenter := h.newTeamIdentityPresenter()
	resp := make([]apitypes.GlobalTask, 0)
	if h.teamSvc != nil {
		resp = append(resp, apiGlobalTasks(h.teamSvc.ListGlobalTaskViews(h.teamDirectory()), presenter)...)
	}
	if h.agentTaskSvc != nil {
		directory := h.teamDirectory()
		for _, task := range h.agentTaskSvc.List() {
			roomTitle := ""
			if directory != nil {
				roomTitle, _ = directory.RoomTitle(task.RoomID)
			}
			resp = append(resp, apiGlobalCoreTask(task, roomTitle, presenter))
		}
	}
	if h.roomTaskSvc != nil {
		for _, task := range h.roomTaskSvc.List("") {
			roomTitle := ""
			if h.im != nil {
				if room, ok := h.im.Room(task.RoomID); ok {
					roomTitle = room.Title
				}
			}
			resp = append(resp, apiGlobalCoreTask(task, roomTitle, presenter))
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleGetGlobalTask(w http.ResponseWriter, r *http.Request) {
	taskID := strings.TrimSpace(pathValue(r, "task_id"))
	if taskID == "" {
		http.NotFound(w, r)
		return
	}
	presenter := h.newTeamIdentityPresenter()
	if h.roomTaskSvc != nil {
		if task, found := h.roomTaskSvc.Resolve(taskID); found {
			roomTitle := ""
			if h.im != nil {
				if room, ok := h.im.Room(task.RoomID); ok {
					roomTitle = room.Title
				}
			}
			writeJSON(w, http.StatusOK, apiGlobalCoreTask(task, roomTitle, presenter))
			return
		}
	}
	if h.agentTaskSvc != nil {
		for _, task := range h.agentTaskSvc.List() {
			if task.ID == taskID {
				writeJSON(w, http.StatusOK, apiGlobalCoreTask(task, "", presenter))
				return
			}
		}
	}
	if h.teamSvc != nil {
		for _, task := range h.teamSvc.ListGlobalTaskViews(h.teamDirectory()) {
			if task.Task.ID == taskID {
				writeJSON(w, http.StatusOK, apiGlobalTask(task, presenter))
				return
			}
		}
	}
	http.Error(w, "task not found", http.StatusNotFound)
}

func (h *Handler) handleCreateTeamTasksBatch(w http.ResponseWriter, r *http.Request) {
	var req apitypes.CreateTeamTasksBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	channel := team.NormalizeExecutionChannel(req.ExecutionChannel)
	svc, adapter, ok := h.requireTeamComponentsForChannel(w, channel)
	if !ok {
		return
	}
	teamID := pathValue(r, "team_id")
	result, err := svc.CreateTasksWithExecutionRoom(r.Context(), teamCreateTaskBatchInput(teamID, req), adapter, h.teamDirectory(channel))
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, apiCreateTasksBatchResponse(result, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleClaimNextTask(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req apitypes.ClaimNextTeamTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	teamID := pathValue(r, "team_id")
	if teamID == "" {
		teamID = strings.TrimSpace(req.TeamID)
	}
	item, err := svc.ClaimNext(teamID, strings.TrimSpace(req.ParticipantID))
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apiTask(item, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleClaimTeamTask(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req apitypes.ClaimTeamTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	item, err := svc.ClaimTask(team.ClaimTaskInput{
		TeamID:        pathValue(r, "team_id"),
		TaskID:        pathValue(r, "task_id"),
		ParticipantID: strings.TrimSpace(req.ParticipantID),
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apiTask(item, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleUpdateTeamTask(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req struct {
		apitypes.PatchTeamTaskRequest
		ActorID string `json:"actor_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	item, err := svc.UpdateTaskStatus(team.UpdateTaskStatusInput{
		TeamID:  pathValue(r, "team_id"),
		TaskID:  pathValue(r, "task_id"),
		ActorID: strings.TrimSpace(req.ActorID),
		Status:  strings.TrimSpace(req.Status),
		Result:  strings.TrimSpace(req.Result),
		Error:   strings.TrimSpace(req.Error),
		Reason:  strings.TrimSpace(req.Reason),
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apiTask(item, h.newTeamIdentityPresenter()))
}

func (h *Handler) handlePlanTeamTask(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req struct {
		apitypes.PlanTeamTaskRequest
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	var adapter team.TeamChannelAdapter
	_, parent, err := h.teamTaskForRequest(pathValue(r, "team_id"), pathValue(r, "task_id"))
	if err != nil {
		writeTeamError(w, err)
		return
	}
	directory := h.teamDirectory(parent.ExecutionChannel)
	if req.AutoStart {
		var adapterOK bool
		_, adapter, adapterOK = h.requireTeamComponentsForChannel(w, parent.ExecutionChannel)
		if !adapterOK {
			return
		}
		directory = h.teamDirectory(parent.ExecutionChannel)
	}
	if !teamTaskHasChildren(svc, pathValue(r, "team_id"), pathValue(r, "task_id")) {
		if h.startTeamPlanJob(pathValue(r, "team_id"), pathValue(r, "task_id")) {
			go h.runTeamPlanJob(context.Background(), team.PlanTaskWorkflowInput{
				TeamID:    pathValue(r, "team_id"),
				TaskID:    pathValue(r, "task_id"),
				ActorID:   strings.TrimSpace(req.ActorID),
				AutoStart: req.AutoStart,
			}, adapter, directory)
		}
		writeJSON(w, http.StatusOK, apitypes.PlanTeamTaskResponse{
			Task:     apiTask(parent, h.newTeamIdentityPresenter()),
			Planning: true,
		})
		return
	}
	result, err := svc.PlanTaskWithOptionalStart(r.Context(), team.PlanTaskWorkflowInput{
		TeamID:    pathValue(r, "team_id"),
		TaskID:    pathValue(r, "task_id"),
		ActorID:   strings.TrimSpace(req.ActorID),
		AutoStart: req.AutoStart,
	}, adapter, directory, team.NewManagerPlanner(h.llm, directory))
	if err != nil {
		writeTeamPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apiPlanTaskWorkflowResponse(result, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleStartTeamTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		apitypes.StartTeamTaskRequest
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	meta, parent, err := h.teamTaskForRequest(pathValue(r, "team_id"), pathValue(r, "task_id"))
	if err != nil {
		writeTeamError(w, err)
		return
	}
	_ = meta
	svc, adapter, ok := h.requireTeamComponentsForChannel(w, parent.ExecutionChannel)
	if !ok {
		return
	}
	item, err := svc.StartTaskWithExecutionRoom(r.Context(), team.StartTaskWithExecutionRoomInput{
		TeamID:  pathValue(r, "team_id"),
		TaskID:  pathValue(r, "task_id"),
		ActorID: strings.TrimSpace(req.ActorID),
	}, adapter, h.teamDirectory(parent.ExecutionChannel))
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apitypes.StartTeamTaskResponse{
		Task:           apiTask(item.Parent, h.newTeamIdentityPresenter()),
		ScheduledTasks: item.ScheduledCount,
	})
}

func (h *Handler) handleAssignTeamTask(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req struct {
		ParticipantID string `json:"participant_id"`
		ActorID       string `json:"actor_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	item, err := svc.AssignTask(team.AssignTaskInput{
		TeamID:     pathValue(r, "team_id"),
		TaskID:     pathValue(r, "task_id"),
		AssignedTo: strings.TrimSpace(req.ParticipantID),
		ActorID:    strings.TrimSpace(req.ActorID),
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apiTask(item, h.newTeamIdentityPresenter()))
}

func (h *Handler) handleListTeamApprovals(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	if !h.ensureTeamExists(w, svc, pathValue(r, "team_id")) {
		return
	}
	writeJSON(w, http.StatusOK, apiApprovals(svc.ListApprovals(pathValue(r, "team_id"))))
}

func (h *Handler) handleCreateTeamApproval(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req apitypes.CreateTeamApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	item, err := svc.RequestApproval(team.RequestApprovalInput{
		TeamID:      pathValue(r, "team_id"),
		TaskID:      strings.TrimSpace(req.TaskID),
		RequestedBy: strings.TrimSpace(req.RequestedBy),
		ApproverID:  strings.TrimSpace(req.ApproverID),
		Kind:        strings.TrimSpace(req.Kind),
		Summary:     strings.TrimSpace(req.Summary),
		Payload:     strings.TrimSpace(req.Payload),
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, apiApproval(item))
}

func (h *Handler) handleResolveTeamApproval(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	var req apitypes.ResolveTeamApprovalRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	item, err := svc.ResolveApproval(team.ResolveApprovalInput{
		TeamID:     pathValue(r, "team_id"),
		ApprovalID: pathValue(r, "approval_id"),
		ApproverID: strings.TrimSpace(req.ApproverID),
		Status:     strings.TrimSpace(req.Status),
		Resolution: strings.TrimSpace(req.Reason),
	})
	if err != nil {
		writeTeamError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apiApproval(item))
}

func (h *Handler) handleListTeamEvents(w http.ResponseWriter, r *http.Request) {
	svc, ok := h.requireTeamService(w)
	if !ok {
		return
	}
	if !h.ensureTeamExists(w, svc, pathValue(r, "team_id")) {
		return
	}
	writeJSON(w, http.StatusOK, apiEvents(svc.ListEvents(pathValue(r, "team_id")), h.newTeamIdentityPresenter()))
}
