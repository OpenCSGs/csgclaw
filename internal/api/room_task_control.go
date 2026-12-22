package api

import (
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
	"encoding/json"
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
			work.RequestID != req.RequestID || !slices.Contains(work.Capabilities, apitypes.ParticipantWorkCapabilityTurnStopV1) {
			continue
		}
		if manager {
			for _, t := range h.roomTaskSvc.List(req.RoomID) {
				if t.ParentID == "" && !roomtask.Terminal(t.Status) && !t.UserPaused {
					if err := h.roomTaskSvc.PauseByUser(req.RoomID, t.ID, roster.ManagerID, 0); err != nil {
						return err
					}
				}
			}
			return nil
		}
		task, found := h.roomTaskSvc.Get(req.RoomID, h.roomTaskIdentityForWork(req.RoomID, work))
		if found && task.ParentID != "" && h.roomTaskExecutionMatches(req.RoomID, task, task.Attempt, work) {
			return h.roomTaskSvc.PauseByUser(req.RoomID, task.ID, task.AssignedTo, task.Attempt)
		}
	}
	return nil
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
