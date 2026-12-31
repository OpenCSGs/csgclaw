package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

func (h *Handler) handleRoomTaskContext(w http.ResponseWriter, r *http.Request) {
	meta, ok := h.roomSchedulingContext(pathValue(r, "id"))
	if !ok {
		http.Error(w, "collaboration room unavailable", http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, h.roomContextFacts(meta))
}

func (h *Handler) roomContextFacts(meta roomtask.Roster) map[string]any {
	room, _ := h.im.RoomHeader(meta.RoomID)
	type member struct {
		ID          string `json:"participant_id"`
		Name        string `json:"name"`
		Role        string `json:"role"`
		Description string `json:"description,omitempty"`
	}
	members := make([]member, 0, len(room.Members))
	for _, id := range room.Members {
		user, found := h.im.User(id)
		if !found {
			continue
		}
		participantID := h.participantBridgeTargetForRoomMember(id).bridgeID
		item := member{ID: participantID, Name: user.Name, Role: user.Role, Description: user.Description}
		if h.agentEngine != nil {
			if profile, err := h.agentEngine.Agents().Get(context.Background(), h.runtimeAgentIDForBridgeID(participantID), agentengine.AgentGetOptions{}); err == nil {
				item.Name, item.Description = profile.Spec.Name, profile.Spec.Description
			}
		}
		members = append(members, item)
	}
	return map[string]any{"workspace_dir": roomWorkspaceDir(room), "source_team_id": room.SourceTeamID, "collaboration_guide": room.CollaborationGuide, "room_id": room.ID, "manager_id": meta.ManagerID, "members": members, "assignable_worker_ids": meta.WorkerIDs}
}

// roomExecutionContext is read after the per-conversation ingress queue admits
// a turn. Policy, room scope, task state, and the current event are separated so
// the channel can project only changed sections into continuing conversations.
func (h *Handler) roomExecutionContext(request roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
	roomID, participantID := request.RoomID, request.ParticipantID
	sourceID, taskID := request.SourceID, request.TaskID
	room, ok := h.roomForExecution(request)
	if !ok {
		return roomtask.PrivateTurnContext{Skip: request.VideoFeedback || taskID != ""}, nil
	}
	if !room.IsOnDemand() {
		return h.roomSceneContext(room, request)
	}
	roster, ok := h.roomSchedulingContext(roomID)
	if !ok || h.roomTaskSvc == nil {
		return roomtask.PrivateTurnContext{}, fmt.Errorf("collaboration context unavailable")
	}
	actor := h.participantBridgeTargetForRoomMember(participantID)
	manager := actor.matches(roster.ManagerID)
	var guard *roomtask.DispatchGuard
	var skip bool
	role := roomtask.TurnRoleWorker
	scope := map[string]any{"room_id": roomID, "room_type": apitypes.RoomTypeOnDemand, "manager_id": roster.ManagerID,
		"participant_id": actor.bridgeID, "role": "worker"}
	snapshot := map[string]any{}
	turn := h.sceneEvent(room, request)
	if manager {
		role = roomtask.TurnRoleManager
		scope = h.roomContextFacts(roster)
		if room.ScionRepository != "" {
			scope["room_creator_id"] = room.CreatedBy
		}
		scope["role"], scope["participant_id"] = "manager", actor.bridgeID
		scope["room_type"] = apitypes.RoomTypeOnDemand
		all := h.roomTaskSvc.List(roomID)
		selected := map[string]bool{}
		for _, task := range all {
			if task.ParentID == "" && (!roomtask.Terminal(task.Status) || task.ReportStatus != "delivered") {
				selected[task.ID] = true
			}
		}
		byID := map[string]taskcore.Task{}
		for _, task := range all {
			byID[task.ID] = task
		}
		// A feedback event or Worker mention may already have been queued at
		// pause time. Only human input can wake the Manager for a paused goal.
		sender, _ := turn["sender"].(map[string]any)
		if sender["type"] != "human" {
			for _, root := range all {
				if root.UserPaused && (taskID == "" || root.ID == taskID || root.ID == byID[taskID].ParentID) {
					return roomtask.PrivateTurnContext{Skip: true}, nil
				}
			}
		}
		for id := taskID; id != ""; id = byID[id].ParentID {
			selected[id] = true
		}
		tasks := []map[string]any{}
		for _, task := range all {
			if !selected[task.ID] && !selected[task.ParentID] {
				continue
			}
			item := map[string]any{"id": task.ID, "parent_id": task.ParentID, "title": task.Title,
				"status": task.Status, "assigned_to": task.AssignedTo, "attempt": task.Attempt, "depends_on": task.DependsOn,
				"waiting_on_task_id": task.WaitingOnTaskID, "waiting_on_manager": task.WaitingOnManager, "recovery_required": task.RecoveryRequired,
				"report_status": task.ReportStatus, "goal_outcome": task.GoalOutcome, "updated_at": task.UpdatedAt, "created_at": task.CreatedAt, "source_message_id": task.SourceMessageID}
			if task.UserPaused {
				item["user_paused"] = true
			}
			if room.ScionRepository != "" {
				item["scion_branch"], item["scion_review"] = task.ScionBranch, task.ScionReview
				item["scion_issue"], item["scion_path"], item["scion_commit"], item["scion_approved"] = task.ScionIssue, task.ScionPath, task.ScionCommit, task.ScionApproved
			}
			// No shell transcripts or full implementation details in routine wakes.
			if task.ID == taskID || task.Status == taskcore.StatusReview {
				item["worker_tokens"], item["worker_tools"] = task.WorkerTokens, task.WorkerTools
				item["checkpoint_turn"], item["checkpoint_attempt"] = task.CheckpointTurn, task.CheckpointAttempt
				item["result_excerpt"] = contextExcerpt(task.Result, 2000)
				item["error_excerpt"] = contextExcerpt(task.Error, 1000)
				item["review_excerpt"] = contextExcerpt(task.Review, 1000)
			}
			tasks = append(tasks, item)
		}
		snapshot["tasks"], snapshot["has_tasks"] = tasks, len(tasks) > 0
		snapshot["completed_history_omitted"] = true
	} else {
		task, found := h.roomTaskSvc.Get(roomID, taskID)
		if !found || task.ParentID == "" || !actor.matches(task.AssignedTo) {
			return roomtask.PrivateTurnContext{}, fmt.Errorf("worker task context does not match the assignment")
		}
		if parent, found := h.roomTaskSvc.Get(roomID, task.ParentID); found && parent.UserPaused {
			return roomtask.PrivateTurnContext{Skip: true}, nil
		}
		member := false
		for _, id := range roster.WorkerIDs {
			member = member || actor.matches(id)
		}
		if !member {
			return roomtask.PrivateTurnContext{}, fmt.Errorf("worker is no longer a room member")
		}
		guard = h.roomTaskSvc.WorkerDispatch(task)
		attempt := h.roomTaskAttemptForSource(roomID, sourceID)
		if (attempt > 0 && attempt != task.Attempt) || (request.TaskAttempt > 0 && request.TaskAttempt != task.Attempt) {
			return roomtask.PrivateTurnContext{Skip: true}, nil
		}
		// Preserve the verified Scion inputs for inspection after completion.
		// Skip still prevents the execution adapter from starting a new turn.
		skip = !guard.Current()
		snapshot["task"] = task
		if parent, found := h.roomTaskSvc.Get(roomID, task.ParentID); found {
			turn["request_source_message_id"] = parent.SourceMessageID
			snapshot["parent_worker_usage"] = map[string]int64{"tools": parent.WorkerTools, "tokens": parent.WorkerTokens}
		}
		predecessors := []map[string]any{}
		for _, id := range task.DependsOn {
			if dependency, found := h.roomTaskSvc.Get(roomID, id); found {
				input := map[string]any{"id": id, "title": dependency.Title, "status": dependency.Status, "result": dependency.Result}
				if room.ScionRepository != "" {
					input["scion_branch"] = dependency.ScionBranch
					input["scion_commit"], input["scion_path"], input["scion_issue"] = dependency.ScionCommit, dependency.ScionPath, dependency.ScionIssue
				}
				predecessors = append(predecessors, input)
			}
		}
		snapshot["predecessors"] = predecessors
	}
	if attempt := h.roomTaskAttemptForSource(roomID, sourceID); attempt > 0 {
		turn["task_attempt"] = attempt
	}
	if room.ScionRepository != "" {
		scope["scion_repository"] = room.ScionRepository
		if room.ScionBranch != "" {
			scope["scion_branch"] = room.ScionBranch
		}
	}
	scope["workspace_dir"], scope["source_team_id"] = roomWorkspaceDir(room), room.SourceTeamID
	// Repeat the saved guide on every turn, independently of compacted history.
	delete(scope, "collaboration_guide")
	policyID := roomtask.TurnPolicyID(role)
	if policyID == "" {
		return roomtask.PrivateTurnContext{}, fmt.Errorf("collaboration instructions unavailable")
	}
	h.addSceneIdentity(scope, room, request)
	scopeJSON, err := json.Marshal(scope)
	if err != nil {
		return roomtask.PrivateTurnContext{}, err
	}
	snapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return roomtask.PrivateTurnContext{}, err
	}
	turnJSON, err := json.Marshal(turn)
	if err != nil {
		return roomtask.PrivateTurnContext{}, err
	}
	return roomtask.PrivateTurnContext{
		ScionWorkspace: room.ScionRepository != "", Role: role, PolicyID: policyID, Worker: guard, Skip: skip,
		ScopeJSON: string(scopeJSON), SnapshotJSON: string(snapshotJSON), TurnJSON: string(turnJSON),
		CollaborationGuide: room.CollaborationGuide,
	}, nil
}

func (h *Handler) roomForExecution(request roomtask.TurnContextRequest) (im.Room, bool) {
	if !request.VideoFeedback {
		return h.im.RoomHeader(request.RoomID)
	}
	ctx := request.Context
	if ctx == nil {
		ctx = context.Background()
	}
	for ctx.Err() == nil {
		h.autonomousStopsMu.Lock()
		stop := h.autonomousStops[request.RoomID]
		if stop == nil {
			room, ok := h.im.RoomHeader(request.RoomID)
			h.autonomousStopsMu.Unlock()
			return room, ok
		}
		if stop.pauseFailed && stop.count == 0 {
			room, ok := h.im.RoomHeader(request.RoomID)
			if autonomousRoomStopState(room, ok) != stop.roomState {
				// The pause guard only covers the state left by the failed pause.
				// A deleted room, a persisted pause, or a newer human admission
				// that resumed the room makes the sticky guard obsolete.
				h.clearStickyAutonomousStopLocked(request.RoomID, stop)
				h.autonomousStopsMu.Unlock()
				return room, ok
			}
			h.autonomousStopsMu.Unlock()
			select {
			case <-stop.done:
			case <-ctx.Done():
			}
			continue
		}
		h.autonomousStopsMu.Unlock()
		// Read the pause state after Stop has returned and any pause is saved.
		select {
		case <-stop.done:
		case <-ctx.Done():
		}
	}
	return im.Room{}, false
}

func contextExcerpt(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "… [truncated; task get returns full details]"
}

func (h *Handler) handleGetRoomTask(w http.ResponseWriter, r *http.Request) {
	if h.autonomousRoomTaskRead(w, r, false) {
		return
	}
	if !h.requireRoomTasks(w, r) {
		return
	}
	task, ok := h.roomTaskSvc.Get(pathValue(r, "id"), pathValue(r, "task_id"))
	if !ok {
		http.Error(w, "room task not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, h.apiRoomTask(task))
}
