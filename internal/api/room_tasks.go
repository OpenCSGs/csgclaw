package api

import (
	"csgclaw/internal/apitypes"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/taskmeta"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

func (h *Handler) SetRoomTaskCore(core *taskcore.Service) {
	if h.participantBridge != nil {
		h.participantBridge.SetRoomContextProvider(h.roomExecutionContext)
		h.participantBridge.SetWorkerTurnEndHandler(h.endRoomWorkerTurn)
	}
	if core == nil {
		if h.im != nil {
			h.im.SetAutonomousTaskThreadResolver(nil)
		}
		h.roomTaskSvc = nil
		h.autonomousTasks = nil
		return
	}
	h.roomTaskSvc = roomtask.NewService(core, h.roomSchedulingContext, h.deliverRoomTaskProjection)
	h.autonomousTasks = roomtask.NewAutonomousService(core, h.publishAutonomousTaskNotice)
	if h.im != nil {
		h.im.SetAutonomousTaskThreadResolver(core.AutonomousTaskThread)
	}
}

func (h *Handler) endRoomWorkerTurn(end roomtask.WorkerTurnEnd) error {
	if h.roomTaskSvc == nil {
		return nil
	}
	actor := h.participantBridgeTargetForRoomMember(end.ParticipantID).bridgeID
	if end.RecoveryRequired {
		reason := end.Failure
		if end.Stopped {
			reason = "Worker stopped with unverified operations"
		}
		return h.roomTaskSvc.WorkerUncertain(end.RoomID, end.TaskID, actor, end.Attempt, reason)
	}
	if end.Stopped {
		return h.roomTaskSvc.WorkerStopped(end.RoomID, end.TaskID, actor, end.Attempt)
	}
	if end.Succeeded {
		// A worker can explicitly ask its Manager a question and then end
		// this turn while waiting for the reply on the same dispatch.
		if !end.StartedAt.IsZero() && h.im != nil && h.im.HasTaskQuestion(end.RoomID, h.resolveCSGClawParticipantUserID(actor), end.TaskID, end.Attempt, end.StartedAt) {
			return nil
		}
		return h.roomTaskSvc.WorkerSucceeded(end.RoomID, end.TaskID, actor, end.Attempt, end.Result)
	}
	return h.roomTaskSvc.WorkerFailed(end.RoomID, end.TaskID, actor, end.Attempt, end.Result, end.Failure)
}

func (h *Handler) deliverRoomTaskProjection(p roomtask.Projection) error {
	// A durable message acknowledges the IM projection, not necessarily the
	// participant handoff. A turn receipt proves the latter even after restart.
	if prior, found := h.im.MessageBody(p.RoomID, p.ID); found {
		// Legacy notices may predate task metadata. Never replace them or
		// reinterpret a different sender's message as a task notification.
		sender := h.im.ResolveUserID(h.resolveCSGClawParticipantUserID(p.SenderID))
		id, attempt := taskmeta.ID(prior.Metadata), taskmeta.Attempt(prior.Metadata)
		if prior.SenderID != sender || id != "" && id != p.TaskID || attempt > 0 && attempt != p.Attempt {
			return fmt.Errorf("task notification conflicts with saved message %s", p.ID)
		}
		if p.TargetID == "" {
			return nil
		}
		if h.im.HasTurnReceipt(p.RoomID, p.ID, h.resolveCSGClawParticipantUserID(p.TargetID)) {
			return nil
		}
		return h.enqueueTaskNotification(p, prior)
	}
	if p.Kind == "task_reported" || p.Kind == "task_planned" || p.Kind == "task_plan_updated" {
		_, err := h.im.DeliverMessage(im.DeliverMessageRequest{RoomID: p.RoomID, SenderID: h.resolveCSGClawParticipantUserID(p.SenderID), MessageID: p.ID, Content: p.Content, Metadata: taskmeta.Set(map[string]any{"csgclaw": map[string]any{"delivery_kind": p.Kind}}, p.TaskID, p.Attempt)})
		return err
	}
	message, err := h.im.DeliverEvent(im.DeliverEventRequest{RoomID: p.RoomID, SenderID: h.resolveCSGClawParticipantUserID(p.SenderID), MentionID: h.resolveCSGClawParticipantUserID(p.TargetID), MessageID: p.ID, Content: p.Content, Metadata: taskmeta.Set(nil, p.TaskID, p.Attempt), Event: &im.EventPayload{Key: p.Kind, ActorID: p.SenderID, Title: p.Title, TargetIDs: []string{p.TargetID}}})
	if err != nil {
		return err
	}
	return h.enqueueTaskNotification(p, message)
}

func (h *Handler) enqueueTaskNotification(p roomtask.Projection, message im.Message) error {
	// Task delivery must not depend on the best-effort IM broadcast bus.
	// Its UI notification can race this handoff; the bridge deduplicates the
	// stable message ID before and after consumption.
	room, ok := h.im.RoomHeader(p.RoomID)
	if !ok {
		return fmt.Errorf("task notification persisted but room is unavailable")
	}
	sender, ok := h.im.User(message.SenderID)
	if !ok {
		return fmt.Errorf("task notification persisted but sender is unavailable")
	}
	target := h.participantBridgeTargetForBridgeID(p.TargetID)
	queued := h.enqueueParticipantMessageEventForBridgeTarget(room, sender, message, target, "")
	if h.participantBridge != nil {
		subscribers := h.participantBridge.SubscriberCount(target.bridgeID)
		if !queued {
			slog.Warn("room task notification waiting for participant", "phase", "participant_enqueue", "room_id", p.RoomID, "task_id", p.TaskID, "message_id", p.ID, "participant_id", target.bridgeID, "attempt", p.Attempt, "kind", p.Kind, "subscribers", subscribers, "delivery_state", "pending", "action", "check participant binding and runtime; notification is queued")
		} else {
			slog.Debug("room task notification handed off", "phase", "participant_enqueue", "room_id", p.RoomID, "task_id", p.TaskID, "message_id", p.ID, "participant_id", target.bridgeID, "attempt", p.Attempt, "kind", p.Kind, "subscribers", subscribers)
		}
	}
	return nil
}

func (h *Handler) handleRoomTaskMessage(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomTasks(w, r) {
		return
	}
	var req apitypes.RoomTaskMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	roomID, id := pathValue(r, "id"), pathValue(r, "task_id")
	actor, ok := h.roomTaskRuntimeCaller(w, r)
	if !ok {
		return
	}
	roster, ok := h.roomSchedulingContext(roomID)
	if !ok {
		http.Error(w, "room unavailable", http.StatusConflict)
		return
	}
	room, _ := h.im.Room(roomID)
	member := false
	for _, m := range room.Members {
		member = member || actor.matches(m)
	}
	if !member {
		http.Error(w, "sender is not a room member", http.StatusForbidden)
		return
	}
	task, ok := h.roomTaskSvc.Get(roomID, id)
	if !ok {
		http.Error(w, "room task not found", http.StatusNotFound)
		return
	}
	if !actor.matches(roster.ManagerID) {
		if user, ok := h.im.User(h.resolveCSGClawParticipantUserID(actor.bridgeID)); ok && (strings.EqualFold(user.Role, "worker") || strings.EqualFold(user.Role, "agent")) {
			if !actor.matches(task.AssignedTo) {
				http.Error(w, "workers coordinate their own task with the manager", http.StatusForbidden)
				return
			}
		}
	}
	effectiveTarget := h.participantBridgeTargetForRoomMember(roster.ManagerID)
	manager := actor.matches(roster.ManagerID)
	if manager {
		effectiveTarget = h.participantBridgeTargetForRoomMember(task.AssignedTo)
	}
	targetMember := false
	for _, m := range room.Members {
		targetMember = targetMember || effectiveTarget.matches(m)
	}
	if !targetMember {
		http.Error(w, "task counterpart is not a room member", http.StatusConflict)
		return
	}
	if _, ok := h.roomTaskSvc.ResolveMention(roomID, id, effectiveTarget.bridgeID); !ok {
		http.Error(w, "target is not the manager or this task's active assignee", http.StatusConflict)
		return
	}
	if strings.TrimSpace(req.Content) == "" || strings.TrimSpace(req.MessageID) == "" {
		http.Error(w, "content and stable message_id are required", http.StatusBadRequest)
		return
	}
	// Mark the worker's question before delivering the room message so a fast
	// counterpart cannot answer between delivery and the task-state update.
	// Manager replies do not clear the markers; the resumed worker clears them
	// when it re-claims the attempt.
	clearWaiting := false
	if !manager && actor.matches(task.AssignedTo) {
		marked, err := h.roomTaskSvc.MarkWorkerQuestion(roomID, id, actor.bridgeID, task.Attempt, req.MessageID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		clearWaiting = marked
	}
	metadata := taskmeta.Set(nil, id, task.Attempt)
	if !actor.matches(roster.ManagerID) {
		metadata["csgclaw"] = map[string]any{"delivery_kind": "task_question"}
	}
	message, err := h.im.DeliverMessage(im.DeliverMessageRequest{RoomID: roomID, SenderID: h.resolveCSGClawParticipantUserID(actor.bridgeID), MentionID: h.resolveCSGClawParticipantUserID(effectiveTarget.bridgeID), Content: req.Content, MessageID: req.MessageID, Metadata: metadata})
	if err != nil {
		if clearWaiting {
			if clearErr := h.roomTaskSvc.ClearWorkerQuestion(roomID, id, actor.bridgeID, task.Attempt, req.MessageID); clearErr != nil {
				slog.Warn("clear worker question after delivery failure", "room_id", roomID, "task_id", id,
					"attempt", task.Attempt, "error", diagnostics.Redact(clearErr.Error()))
			}
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, message)
}
func (h *Handler) roomSchedulingContext(roomID string) (roomtask.Roster, bool) {
	if h.im == nil {
		return roomtask.Roster{}, false
	}
	room, ok := h.im.RoomHeader(roomID)
	if !ok || room.IsDirect || !room.IsOnDemand() {
		return roomtask.Roster{}, false
	}
	r := roomtask.Roster{RoomID: room.ID}
	for _, id := range room.Members {
		u, found := h.im.User(id)
		if !found {
			continue
		}
		p := h.participantBridgeTargetForRoomMember(id)
		if p.matches(room.ManagerID) {
			if !strings.EqualFold(u.Role, "manager") {
				return roomtask.Roster{}, false
			}
			r.ManagerID = p.bridgeID
			continue
		}
		if strings.EqualFold(u.Role, "worker") || strings.EqualFold(u.Role, "agent") {
			r.WorkerIDs = append(r.WorkerIDs, p.bridgeID)
		}
	}
	return r, r.ManagerID != ""
}
func (h *Handler) requireRoomTasks(w http.ResponseWriter, r *http.Request) bool {
	if h.roomTaskSvc == nil {
		http.Error(w, "room task service is not configured", http.StatusServiceUnavailable)
		return false
	}
	if _, ok := h.roomSchedulingContext(pathValue(r, "id")); !ok {
		http.Error(w, "collaboration room or manager unavailable", http.StatusConflict)
		return false
	}
	return true
}
func (h *Handler) roomTasksResponse(room string) []apitypes.RoomTask {
	items := []apitypes.RoomTask{}
	for _, t := range h.roomTaskSvc.List(room) {
		items = append(items, h.apiRoomTask(t))
	}
	return items
}
func roomTaskError(w http.ResponseWriter, err error) {
	var delivery *roomtask.DeliveryError
	if errors.As(err, &delivery) {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "room_task_delivery_failed", diagnostics.Redact(err.Error()))
		return
	}
	http.Error(w, diagnostics.Redact(err.Error()), http.StatusConflict)
}
func (h *Handler) handleListRoomTasks(w http.ResponseWriter, r *http.Request) {
	if h.autonomousTasks != nil && h.im != nil {
		if room, ok := h.im.Room(pathValue(r, "id")); ok && room.IsAutonomous() {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, h.autonomousRoomTaskViews(room.ID, nil))
			return
		}
	}
	if !h.requireRoomTasks(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, h.roomTasksResponse(pathValue(r, "id")))
}
func (h *Handler) handleCreateRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	var req apitypes.CreateRoomTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	room, _ := h.im.Room(pathValue(r, "id"))
	roster, _ := h.roomSchedulingContext(room.ID)
	requester := ""
	for _, msg := range room.Messages {
		if msg.ID == strings.TrimSpace(req.SourceMessageID) {
			if u, ok := h.im.User(msg.SenderID); ok && !strings.EqualFold(u.Role, "worker") && !strings.EqualFold(u.Role, "agent") && !strings.EqualFold(u.Role, "manager") {
				requester = h.participantBridgeTargetForRoomMember(msg.SenderID).bridgeID
			}
			break
		}
	}
	if requester == "" {
		caller := h.participantBridgeTargetForRoomMember(r.Header.Get("X-CSGClaw-Caller-Agent"))
		if strings.TrimSpace(req.SourceMessageID) != "" && caller.matches(roster.ManagerID) {
			requester = roster.ManagerID
		}
	}
	if requester == "" {
		http.Error(w, "source_message_id must identify the requesting user message or a stable Manager request", http.StatusBadRequest)
		return
	}
	t, err := h.roomTaskSvc.Create(room.ID, strings.TrimSpace(req.SourceMessageID), requester, req.Title, req.Body)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}
func (h *Handler) handlePlanRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	var req apitypes.PlanRoomTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	items := make([]roomtask.PlanItem, 0, len(req.Tasks))
	for _, t := range req.Tasks {
		items = append(items, roomtask.PlanItem{ScionPath: t.ScionPath, IDRef: t.IDRef, Title: t.Title, Body: t.Body, AssignedTo: h.participantBridgeTargetForRoomMember(t.AssignedTo).bridgeID, DependsOnRefs: t.DependsOnRefs})
	}
	room, id := pathValue(r, "id"), pathValue(r, "task_id")
	var err error
	if target, ok := h.im.Room(room); ok && target.ScionRepository != "" {
		req.AutoStart = false
		if err := checkScionPlan(items, id); err != nil {
			roomTaskError(w, err)
			return
		}
	} else {
		for i := range items {
			items[i].ScionPath = ""
		}
	}
	if req.Append {
		err = h.roomTaskSvc.AppendPlan(room, id, req.RequestID, req.Summary, items)
	} else {
		err = h.roomTaskSvc.Plan(room, id, req.Summary, items, req.AutoStart)
	}
	if err != nil {
		roomTaskError(w, err)
		return
	}
	t, _ := h.roomTaskSvc.Get(room, id)
	resp := apitypes.PlanRoomTaskResponse{Task: h.apiRoomTask(t), Started: t.Status == taskcore.StatusInProgress, CreatedTasks: []apitypes.RoomTask{}}
	for _, child := range h.roomTasksResponse(room) {
		if child.ParentID == id {
			resp.CreatedTasks = append(resp.CreatedTasks, child)
			if child.DispatchedAt != nil {
				resp.ScheduledTasks++
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
func (h *Handler) handleStartRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	room, id := pathValue(r, "id"), pathValue(r, "task_id")
	var req struct {
		SourceMessageID string `json:"source_message_id"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	var sourceAt time.Time
	if req.SourceMessageID != "" {
		latest, at := h.im.LatestOnDemandHuman(room)
		if latest != req.SourceMessageID {
			http.Error(w, "resume requires the latest user message in this room", http.StatusConflict)
			return
		}
		sourceAt = at
	}
	if err := h.roomTaskSvc.StartFromMessage(room, id, sourceAt); err != nil {
		roomTaskError(w, err)
		return
	}
	t, _ := h.roomTaskSvc.Get(room, id)
	writeJSON(w, http.StatusOK, apitypes.StartRoomTaskResponse{Task: h.apiRoomTask(t)})
}
func (h *Handler) handleClaimRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomTasks(w, r) {
		return
	}
	var req apitypes.ClaimRoomTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.updateRoomTask(w, r, taskcore.StatusInProgress, "", "", req.Attempt)
}
func (h *Handler) handleUpdateRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomTasks(w, r) {
		return
	}
	var req apitypes.UpdateRoomTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reason := req.Error
	if reason == "" {
		reason = req.Reason
	}
	h.updateRoomTask(w, r, req.Status, req.Result, reason, req.Attempt)
}
func (h *Handler) updateRoomTask(w http.ResponseWriter, r *http.Request, status, result, reason string, attempt int) {
	actor, ok := h.roomTaskRuntimeCaller(w, r)
	if !ok {
		return
	}
	start := time.Now()
	roomID, taskID := pathValue(r, "id"), pathValue(r, "task_id")
	if target, ok := h.im.Room(roomID); ok && target.ScionRepository != "" {
		h.updateScionWorker(w, r, target, taskID, actor.bridgeID, status, result, reason, attempt)
		return
	}
	t, err := h.roomTaskSvc.UpdateExecution(roomID, taskID, actor.bridgeID, status, result, reason, attempt)
	operation := "update"
	if status == taskcore.StatusInProgress {
		operation = "claim"
	}
	phase := "task_commit"
	var delivery *roomtask.DeliveryError
	if errors.As(err, &delivery) {
		phase = "message_projection"
	}
	attrs := []any{"phase", phase, "operation", operation, "room_id", roomID, "task_id", taskID, "participant_id", actor.bridgeID, "requested_attempt", attempt, "current_attempt", t.Attempt, "assigned_to", t.AssignedTo, "task_status", t.Status, "claimed_by", t.ClaimedBy, "duration", time.Since(start)}
	if err != nil {
		attrs = append(attrs, "error", diagnostics.Redact(err.Error()))
		slog.Warn("room task execution request failed", attrs...)
		roomTaskError(w, fmt.Errorf("room task %s %s by %s (attempt %d, current attempt %d, status %s): %w", taskID, operation, actor.bridgeID, attempt, t.Attempt, t.Status, err))
		return
	}
	slog.Info("room task execution state committed", attrs...)
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}

func (h *Handler) roomTaskRuntimeCaller(w http.ResponseWriter, r *http.Request) (participantBridgeTarget, bool) {
	caller := h.participantBridgeTargetForRoomMember(r.Header.Get("X-CSGClaw-Caller-Agent"))
	if strings.TrimSpace(caller.bridgeID) == "" {
		slog.Warn("room task runtime caller missing", "phase", "authorization", "room_id", pathValue(r, "id"), "task_id", pathValue(r, "task_id"), "action", "use the assigned Worker's runtime credential")
		http.Error(w, "runtime caller identity is required", http.StatusForbidden)
		return participantBridgeTarget{}, false
	}
	return caller, true
}
func (h *Handler) handleReportRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	var req struct {
		Outcome string `json:"outcome"`
		Summary string `json:"summary"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	t, err := h.roomTaskSvc.Report(pathValue(r, "id"), pathValue(r, "task_id"), req.Outcome, req.Summary)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}
func (h *Handler) handleRetryRoomDelivery(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomTasks(w, r) {
		return
	}
	if err := h.roomTaskSvc.RetryDelivery(pathValue(r, "id")); err != nil {
		roomTaskError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, h.roomTasksResponse(pathValue(r, "id")))
}

func (h *Handler) apiRoomTask(t taskcore.Task) apitypes.RoomTask {
	out := apitypes.RoomTask{Task: t}
	if user, ok := h.im.User(h.resolveCSGClawParticipantUserID(t.AssignedTo)); ok {
		out.AssignedToAgentName = user.Name
	}
	return out
}
func (h *Handler) requireRoomManager(w http.ResponseWriter, r *http.Request) bool {
	if !h.requireRoomTasks(w, r) {
		return false
	}
	roster, _ := h.roomSchedulingContext(pathValue(r, "id"))
	if caller := strings.TrimSpace(r.Header.Get("X-CSGClaw-Caller-Agent")); caller != "" && !h.participantBridgeTargetForRoomMember(caller).matches(roster.ManagerID) {
		http.Error(w, "only the room Manager coordinates parent tasks and dispatch/review", http.StatusForbidden)
		return false
	}
	return true
}
func (h *Handler) handleDispatchRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	var req struct {
		AssignedTo string `json:"assigned_to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	assignee := ""
	if req.AssignedTo != "" {
		assignee = h.participantBridgeTargetForRoomMember(req.AssignedTo).bridgeID
	}
	start := time.Now()
	roomID, taskID := pathValue(r, "id"), pathValue(r, "task_id")
	if target, ok := h.im.Room(roomID); ok && target.ScionRepository != "" {
		h.dispatchScionRetry(w, r, target, taskID, assignee)
		return
	}
	err := h.roomTaskSvc.Dispatch(roomID, taskID, assignee)
	t, _ := h.roomTaskSvc.Get(roomID, taskID)
	attrs := []any{"phase", "task_dispatch", "operation", "dispatch", "room_id", roomID, "task_id", taskID, "participant_id", t.AssignedTo, "attempt", t.Attempt, "task_status", t.Status, "waiting_on_task_id", t.WaitingOnTaskID, "duration", time.Since(start)}
	if err != nil {
		slog.Warn("room task dispatch failed", append(attrs, "error", diagnostics.Redact(err.Error()))...)
		roomTaskError(w, fmt.Errorf("room task %s dispatch (status %s, attempt %d): %w", taskID, t.Status, t.Attempt, err))
		return
	}
	slog.Info("room task dispatch recorded", attrs...)
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}
func (h *Handler) handleReviewRoomTask(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	var req apitypes.ReviewRoomTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if target, ok := h.im.Room(pathValue(r, "id")); ok && target.ScionRepository != "" {
		h.reviewScionTask(w, r, target, pathValue(r, "task_id"), req)
		return
	}
	if err := h.roomTaskSvc.Review(pathValue(r, "id"), pathValue(r, "task_id"), req.Attempt, req.Accept, req.Summary); err != nil {
		roomTaskError(w, err)
		return
	}
	t, _ := h.roomTaskSvc.Get(pathValue(r, "id"), pathValue(r, "task_id"))
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}
