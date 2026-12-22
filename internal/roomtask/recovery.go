package roomtask

import (
	"csgclaw/internal/taskcore"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// PauseByUser suspends scheduling without closing the goal or discarding results.
// Manager turns coordinate the room. Worker turns must match the exact dispatch.
func (s *Service) PauseByUser(room, id, actor string, attempt int) error {
	return s.changeState(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		if a.Root.ID == id {
			if actor != r.ManagerID {
				return fmt.Errorf("invalid room manager")
			}
		} else if c := child(a, id); c == nil || c.AssignedTo != actor || attempt < 1 || c.Attempt != attempt || !running(*c) {
			return nil
		}
		if Terminal(a.Root.Status) || a.Root.Status == taskcore.StatusStopping || a.Root.UserPaused {
			return nil
		}
		now := time.Now().UTC()
		a.Root.UserPaused, a.Root.LastUserPauseAt, a.Root.UpdatedAt = true, now, now
		// Revoke unclaimed assignments. A fresh dispatch must allocate a new attempt.
		for i := range a.Children {
			c := &a.Children[i]
			if c.Status == taskcore.StatusAssigned && c.DispatchedAt != nil {
				c.Status, c.DispatchedAt, c.UpdatedAt = taskcore.StatusPending, nil, now
			}
		}
		return nil
	})
}

// RequestStop revokes work not yet claimed. Running work remains running until
// the execution controller confirms its exact attempt stopped (or it reports).
func (s *Service) RequestStop(room, id string) error {
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		if a.Root.ID != id {
			return fmt.Errorf("stop requires a parent task")
		}
		if Terminal(a.Root.Status) || a.Root.Status == taskcore.StatusStopping {
			return nil
		}
		a.Root.UserPaused = false
		a.Root.Status = taskcore.StatusStopping
		a.Root.UpdatedAt = time.Now().UTC()
		for i := range a.Children {
			c := &a.Children[i]
			// A worker waiting for a Manager answer has already ended its turn;
			// there is no live execution to stop, so a parent stop can cancel it
			// immediately instead of waiting for a stop confirmation that will
			// never arrive.
			if c.Status == taskcore.StatusInProgress && c.WaitingOnManager && !c.RecoveryRequired {
				c.Status, c.Error, c.WaitingOnTaskID = taskcore.StatusCancelled, "parent stop requested", ""
				clearWaiting(c)
				appendEvent(a, taskcore.EventTaskCancelled, c, r.ManagerID, c.Error)
				continue
			}
			if c.Status == taskcore.StatusInProgress || c.RecoveryRequired || Terminal(c.Status) {
				continue
			}
			c.Status, c.Error, c.WaitingOnTaskID = taskcore.StatusCancelled, "parent stop requested", ""
			clearWaiting(c)
			appendEvent(a, taskcore.EventTaskCancelled, c, r.ManagerID, c.Error)
		}
		feedback(a, r, &a.Root, "Parent stop requested. Do not dispatch more work. Await exact execution stop confirmations and preserve all existing results, then report the parent with outcome stopped.")
		return nil
	})
}

// Recover is called once when the host opens its persisted task store. It never
// replays an uncertain execution. Manager verification is required before retry.
func (s *Service) Recover() error {
	rooms, err := s.RecoverState()
	if err != nil {
		return err
	}
	return s.ReplayDeliveries(rooms)
}

// RecoverState updates unfinished persisted tasks to recovery-required states
// without replaying IM notifications. Call ReplayDeliveries after HTTP and
// agent runtimes are ready.
func (s *Service) RecoverState() ([]string, error) {
	roomsMap, err := s.recoverUnfinished()
	if err != nil {
		return nil, err
	}
	rooms := make([]string, 0, len(roomsMap))
	for room := range roomsMap {
		rooms = append(rooms, room)
	}
	slices.Sort(rooms)
	return rooms, nil
}

// ReplayDeliveries replays pending room task projections for the given rooms.
func (s *Service) ReplayDeliveries(rooms []string) error {
	var failures []error
	for _, room := range rooms {
		if err := s.RetryDelivery(room); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Service) recoverUnfinished() (map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rooms := map[string]bool{}
	for _, root := range s.List("") {
		if root.ParentID != "" {
			continue
		}
		// Delivery state is not persisted per event. After a restart the first
		// mutation in a room must still replay any undelivered projection, even
		// if that mutation is a no-op retry of an earlier operation. Bump the
		// generation as well so a replay already in flight cannot clear this
		// recovered marker.
		s.deliveryGeneration[root.RoomID]++
		s.pendingDelivery[root.RoomID] = true
		if Terminal(root.Status) {
			if root.ReportStatus == "pending" {
				rooms[root.RoomID] = true
			}
			continue
		}
		r, err := s.members(root.RoomID)
		if err != nil {
			continue
		}
		if err := s.core.Mutate(root.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
			// Older versions queued goals behind the oldest parent in the room.
			if a.Root.Status == taskcore.StatusQueued {
				a.Root.Status, a.Root.UpdatedAt = taskcore.StatusAssigned, time.Now().UTC()
				feedback(a, r, &a.Root, "Review this goal and explicitly dispatch ready work independently of other room goals.")
			}
			for i := range a.Children {
				c := &a.Children[i]
				// A legacy wait for another task has no outstanding execution to replay.
				if c.Status == taskcore.StatusBlocked && c.WaitingOnTaskID != "" && !c.RecoveryRequired && a.Root.Status != taskcore.StatusStopping {
					c.Status, c.WaitingOnTaskID, c.Error, c.UpdatedAt = taskcore.StatusPending, "", "", time.Now().UTC()
					feedback(a, r, c, c.ID+": previous worker capacity wait cleared; check dependencies and explicitly dispatch if appropriate")
				}
				if !running(*c) {
					continue
				}
				c.Status, c.RecoveryRequired = taskcore.StatusBlocked, true
				clearWaiting(c)
				c.Error = "service restarted; verify the previous execution and saved artifacts before resuming"
				c.UpdatedAt = time.Now().UTC()
				feedback(a, r, c, c.ID+": "+c.Error)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		// Replay stable event IDs even if a previous startup saved the recovery
		// feedback and exited before delivering it.
		rooms[root.RoomID] = true
	}
	return rooms, nil
}

func (s *Service) ResolveRecovery(room, id string, attempt int, assessment string) error {
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		c := child(a, id)
		if c == nil || c.Attempt != attempt || attempt < 1 || strings.TrimSpace(assessment) == "" {
			return fmt.Errorf("current attempt and recovery assessment are required")
		}
		// A missing lease during stop needs the same explicit assessment as
		// a service restart. The API verifies that this attempt has no live work.
		unconfirmedStop := a.Root.Status == taskcore.StatusStopping && c.Status == taskcore.StatusInProgress
		if !c.RecoveryRequired && !unconfirmedStop {
			return fmt.Errorf("task is not awaiting recovery")
		}
		c.RecoveryRequired = false
		c.Error = assessment
		if a.Root.Status == taskcore.StatusStopping {
			c.Status = taskcore.StatusCancelled
			clearWaiting(c)
			feedback(a, r, c, c.ID+": stop verified. Summarize the parent once all workers have stopped.")
		}
		appendEvent(a, "task.recovered", c, r.ManagerID, assessment)
		return nil
	})
}

func (s *Service) Events(room, id string) []taskcore.TaskEvent {
	t, ok := s.Get(room, id)
	if !ok {
		return nil
	}
	for t.ParentID != "" {
		t, ok = s.Get(room, t.ParentID)
		if !ok {
			return nil
		}
	}
	return s.core.Events(t.ID)
}

func (s *Service) SourceAttempt(room, source string) int {
	_, e, _ := s.sourceEvent(room, source)
	return e.Attempt
}

// CancelAgentTasks runs after the Agent Engine has drained the archived agent.
// Other workers and the parent task keep their existing progress.
func (s *Service) CancelAgentTasks(actors []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, task := range s.List("") {
		if task.ParentID == "" || !slices.Contains(actors, task.AssignedTo) || Terminal(task.Status) {
			continue
		}
		if err := s.core.Mutate(task.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
			t := child(a, task.ID)
			if t == nil || Terminal(t.Status) {
				return nil
			}
			t.Status, t.Error, t.WaitingOnTaskID = taskcore.StatusCancelled, "agent archived", ""
			t.RecoveryRequired = false
			t.UpdatedAt = time.Now().UTC()
			appendEvent(a, taskcore.EventTaskCancelled, t, task.AssignedTo, t.Error)
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
