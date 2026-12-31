package api

import (
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

type roomWorkReader interface {
	ActiveWork(string) []apitypes.ParticipantWorkUpdate
}

func (h *Handler) RecoverRoomTasks() error {
	if err := h.RecoverRoomTaskState(); err != nil {
		return err
	}
	h.ReplayPendingRoomTaskDeliveries()
	return nil
}

func (h *Handler) RecoverRoomTaskState() error {
	if h == nil || h.roomTaskSvc == nil {
		return nil
	}
	rooms, err := h.roomTaskSvc.RecoverState()
	if err != nil {
		return err
	}
	h.roomTaskRecoveryMu.Lock()
	h.pendingRoomTaskRecoveryRooms = rooms
	h.roomTaskRecoveryMu.Unlock()
	return nil
}

func (h *Handler) ReplayPendingRoomTaskDeliveries() {
	h.replayPendingRoomTasks()
}

// Retry only failed rooms, using stable notification IDs. No task or tool
// execution is replayed by the recovery loop.
func (h *Handler) RetryStartupDeliveries(ctx context.Context) {
	for attempt := 0; attempt < 5 && ctx.Err() == nil; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second << (attempt - 1)):
			}
		}
		if !h.replayPendingRoomTasks() {
			return
		}
	}
}
func (h *Handler) replayPendingRoomTasks() bool {
	if h == nil || h.roomTaskSvc == nil {
		return false
	}
	h.roomTaskRecoveryMu.Lock()
	rooms := h.pendingRoomTaskRecoveryRooms
	h.pendingRoomTaskRecoveryRooms = nil
	h.roomTaskRecoveryMu.Unlock()
	var failed []string
	for _, room := range rooms {
		if err := h.roomTaskSvc.RetryDelivery(room); err != nil {
			slog.Warn("room task recovery notification pending", "room_id", room, "error", err)
			failed = append(failed, room)
		}
	}
	if len(failed) == 0 {
		return false
	}
	h.roomTaskRecoveryMu.Lock()
	h.pendingRoomTaskRecoveryRooms = append(h.pendingRoomTaskRecoveryRooms, failed...)
	h.roomTaskRecoveryMu.Unlock()
	return true
}
func (h *Handler) handleRoomTaskEvents(w http.ResponseWriter, r *http.Request) {
	if h.autonomousRoomTaskRead(w, r, true) {
		return
	}
	if !h.requireRoomTasks(w, r) {
		return
	}
	room, id := pathValue(r, "id"), pathValue(r, "task_id")
	if _, ok := h.roomTaskSvc.Get(room, id); !ok {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, h.roomTaskSvc.Events(room, id))
}
func (h *Handler) handleRoomTaskRecover(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	var req struct {
		Attempt    int    `json:"attempt"`
		Assessment string `json:"assessment"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	room, id := pathValue(r, "id"), pathValue(r, "task_id")
	task, found := h.roomTaskSvc.Get(room, id)
	if !found {
		http.NotFound(w, r)
		return
	}
	if leases, ok := h.participantWork.(roomWorkReader); ok {
		for _, l := range leases.ActiveWork(room) {
			if h.roomTaskExecutionMatches(room, task, req.Attempt, l) {
				http.Error(w, "previous task still has an active execution; stop it first", http.StatusConflict)
				return
			}
		}
	} else if task.Status == taskcore.StatusInProgress {
		writeCodedAPIError(w, http.StatusConflict, "room_task_stop_unconfirmed", "Cannot verify the active execution while the execution controller is unavailable.")
		return
	}
	if err := h.roomTaskSvc.ResolveRecovery(room, id, req.Attempt, req.Assessment); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	t, _ := h.roomTaskSvc.Get(room, id)
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}

// Pause before runtime cancellation can synchronously publish a worker outcome.
// A Manager turn can be unscoped or carry the ID of a worker's feedback.
func (h *Handler) pauseParticipantGoals(participantID string, req apitypes.ParticipantWorkStopRequest, all bool) error {
	reader, ok := h.participantWork.(roomWorkReader)
	if !ok {
		return nil
	}
	roster, ok := h.roomSchedulingContext(req.RoomID)
	if !ok {
		return nil
	}
	manager := h.participantBridgeTargetForRoomMember(roster.ManagerID).matches(participantID)
	if !manager && !all {
		return nil
	}
	for _, work := range reader.ActiveWork(req.RoomID) {
		if work.RoomID != req.RoomID || work.ParticipantID != participantID || work.LeaseID != req.LeaseID ||
			work.RequestID != req.RequestID {
			continue
		}
		if !slices.Contains(work.Capabilities, apitypes.ParticipantWorkCapabilityTurnStopV1) &&
			!h.hasLiveTurnTargetForWork(participantID, work) {
			continue
		}
		if manager {
			return h.pauseRoomTaskRoots(req.RoomID, roster.ManagerID)
		}
		task, found := h.roomTaskSvc.Get(req.RoomID, h.roomTaskIdentityForWork(req.RoomID, work))
		if found && task.ParentID != "" && h.roomTaskExecutionMatches(req.RoomID, task, task.Attempt, work) {
			return h.roomTaskSvc.PauseByUser(req.RoomID, task.ID, task.AssignedTo, task.Attempt)
		}
	}
	return nil
}

func (h *Handler) hasLiveTurnTargetForWork(participantID string, work apitypes.ParticipantWorkUpdate) bool {
	checker, ok := h.participantWork.(interface {
		HasTurnTargetByRequest(participantID, roomID, requestID, threadRootID string) bool
	})
	if !ok {
		return false
	}
	return checker.HasTurnTargetByRequest(participantID, work.RoomID, work.RequestID, work.ThreadRootID)
}

func (h *Handler) pauseRoomTaskRoots(roomID, managerID string) error {
	if h == nil || h.roomTaskSvc == nil {
		return nil
	}
	var pauseErrs []error
	for _, t := range h.roomTaskSvc.List(roomID) {
		if t.ParentID == "" && !roomtask.Terminal(t.Status) && !t.UserPaused {
			if err := h.roomTaskSvc.PauseByUser(roomID, t.ID, managerID, 0); err != nil {
				pauseErrs = append(pauseErrs, fmt.Errorf("pause goal %s: %w", t.ID, err))
			}
		}
	}
	return errors.Join(pauseErrs...)
}

// pauseLiveParticipantGoals pauses the goal associated with a live runtime
// turn when its lease record is already gone. It resolves the worker task from
// the request's dispatch source and requires the exact current attempt so a
// stale request cannot pause a reassigned or newer attempt.
func (h *Handler) pauseLiveParticipantGoals(participantID, roomID, requestID string) (bool, error) {
	if h == nil || h.roomTaskSvc == nil || strings.TrimSpace(participantID) == "" {
		return false, nil
	}
	roster, ok := h.roomSchedulingContext(roomID)
	if !ok {
		slog.Warn("request stop could not resolve room roster for goal pause",
			"room_id", roomID, "request_id", requestID, "participant_id", participantID)
		return false, nil
	}
	if h.participantBridgeTargetForRoomMember(roster.ManagerID).matches(participantID) {
		return true, h.pauseRoomTaskRoots(roomID, roster.ManagerID)
	}
	task, found := h.roomTaskSvc.Get(roomID, h.roomTaskIDForSource(roomID, requestID))
	if !found || task.ParentID == "" {
		slog.Warn("request stop found no live goal task for participant",
			"room_id", roomID, "request_id", requestID, "participant_id", participantID)
		return false, nil
	}
	if !h.participantBridgeTargetForRoomMember(task.AssignedTo).matches(participantID) {
		slog.Warn("request stop goal task belongs to another participant",
			"room_id", roomID, "request_id", requestID, "participant_id", participantID, "assigned_to", task.AssignedTo, "task_id", task.ID)
		return false, nil
	}
	attempt := h.roomTaskAttemptForSource(roomID, requestID)
	if attempt <= 0 || attempt != task.Attempt {
		slog.Warn("request stop goal task attempt no longer matches",
			"room_id", roomID, "request_id", requestID, "participant_id", participantID, "task_id", task.ID, "attempt", attempt, "task_attempt", task.Attempt)
		return false, nil
	}
	return true, h.roomTaskSvc.PauseByUser(roomID, task.ID, task.AssignedTo, task.Attempt)
}

func (h *Handler) handleRoomTaskStop(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomManager(w, r) {
		return
	}
	room, id := pathValue(r, "id"), pathValue(r, "task_id")
	if task, ok := h.roomTaskSvc.Get(room, id); ok && task.ParentID != "" {
		writeCodedAPIError(w, http.StatusConflict, "room_task_parent_required", "Stop the parent task or stop the individual worker in the conversation.")
		return
	}
	if err := h.roomTaskSvc.RequestStop(room, id); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	reader, readable := h.participantWork.(roomWorkReader)
	controller, controllable := h.participantWork.(worklease.ParticipantWorkController)
	problems := []string{}
	for _, t := range h.roomTaskSvc.List(room) {
		if t.ParentID != id || t.Status != taskcore.StatusInProgress {
			continue
		}
		if !readable || !controllable {
			problems = append(problems, "execution controller unavailable for "+t.ID)
			continue
		}
		found := false
		for _, l := range reader.ActiveWork(room) {
			if !h.roomTaskExecutionMatches(room, t, t.Attempt, l) {
				continue
			}
			found = true
			ctx, cancel := context.WithTimeout(r.Context(), participantTurnStopTimeout)
			_, err := controller.RequestStop(ctx, l.ParticipantID, apitypes.ParticipantWorkStopRequest{RoomID: room, LeaseID: l.LeaseID, RequestID: l.RequestID})
			cancel()
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", t.ID, err))
			}
		}
		if !found {
			problems = append(problems, fmt.Sprintf("%s: awaiting execution confirmation; verify the current turn and saved work before using task recover for attempt %d", t.ID, t.Attempt))
		}
	}
	if len(problems) > 0 {
		writeCodedAPIError(w, http.StatusConflict, "room_task_stop_unconfirmed", "stop saved; "+strings.Join(problems, "; "))
		return
	}
	t, _ := h.roomTaskSvc.Get(room, id)
	writeJSON(w, http.StatusOK, h.apiRoomTask(t))
}

func (h *Handler) roomTaskExecutionMatches(room string, task taskcore.Task, attempt int, work apitypes.ParticipantWorkUpdate) bool {
	return h.roomTaskIdentityForWork(room, work) == task.ID &&
		h.roomTaskAttemptForWork(room, work) == attempt &&
		h.participantBridgeTargetForRoomMember(task.AssignedTo).matches(work.ParticipantID)
}

func (h *Handler) roomTaskIdentityForWork(room string, work apitypes.ParticipantWorkUpdate) string {
	if id := strings.TrimSpace(work.TaskID); id != "" {
		return id
	}
	return h.roomTaskIDForSource(room, work.RequestID)
}

func (h *Handler) roomTaskAttemptForWork(room string, work apitypes.ParticipantWorkUpdate) int {
	if work.TaskAttempt > 0 {
		return work.TaskAttempt
	}
	return h.roomTaskAttemptForSource(room, work.RequestID)
}
