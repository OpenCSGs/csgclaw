package roomtask

import (
	"log/slog"
	"strings"
	"time"

	"csgclaw/internal/taskcore"
)

// ExpireOverdue fails room tasks that outstayed their deadline.
//
// Room tasks used to be invisible to the team sweep: they live in another
// assignment bucket, so a stalled room task stayed in_progress across restarts
// and kept re-notifying its manager on every boot. The policy itself lives in
// taskcore so a room task and a team task cannot drift apart.
func (s *Service) ExpireOverdue(room string, now time.Time) int {
	if s == nil || s.core == nil {
		return 0
	}
	room = strings.TrimSpace(room)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closingRooms[room] {
		return 0
	}
	expired := 0
	for _, task := range s.List(room) {
		// A task parked for recovery is waiting on a human, not on work.
		if task.RecoveryRequired || !taskcore.CanExpire(task.Status) {
			continue
		}
		// A parent is not stalled while its plan is still running; its own
		// UpdatedAt only moves when a child reports.
		if task.ParentID == "" && !s.planSettled(room, task.ID) {
			continue
		}
		reason, overdue := taskcore.DeadlineReason(task.Status, task.TimeoutAt, task.UpdatedAt, now)
		if !overdue {
			continue
		}
		if _, err := s.core.Expire(taskcore.ExpireInput{TaskID: task.ID, ActorID: taskExpiryActorID, Reason: reason}); err != nil {
			slog.Warn("room task expiry failed", "phase", "task_expiry", "room_id", room, "task_id", task.ID, "error", err)
			continue
		}
		expired++
	}
	return expired
}

// planSettled reports that no child below the parent can still make progress on
// its own. Recovery-required children deliberately keep the parent open.
func (s *Service) planSettled(room, parentID string) bool {
	for _, task := range s.List(room) {
		if task.ParentID != parentID || Terminal(task.Status) {
			continue
		}
		return false
	}
	return true
}

// taskExpiryActorID labels deadline events: no participant caused them.
const taskExpiryActorID = "system"
