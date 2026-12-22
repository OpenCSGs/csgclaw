package roomtask

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"csgclaw/internal/diagnostics"
	"csgclaw/internal/taskcore"
)

// DeliveryError means the ledger is saved but an IM projection could not be
// delivered. Retrying delivery preserves task IDs and execution attempts.
type DeliveryError struct {
	Projection Projection
	Err        error
}

func (e *DeliveryError) Error() string {
	p := e.Projection
	return fmt.Sprintf("task state saved; notification delivery failed (room=%s task=%s message=%s participant=%s attempt=%d kind=%s); run task retry-delivery --room %s without rerunning work or restarting Serve: %v", p.RoomID, p.TaskID, p.ID, p.TargetID, p.Attempt, p.Kind, p.RoomID, diagnostics.Redact(e.Err.Error()))
}
func (e *DeliveryError) Unwrap() error { return e.Err }

func eventID(root string, seq int64) string { return fmt.Sprintf("task:%s:event:%d", root, seq) }

// Resolve only a committed event belonging to the requested room. Normal
// chat sources do not require enumerating the room's entire task history.
func (s *Service) sourceEvent(room, source string) (taskcore.Task, taskcore.TaskEvent, bool) {
	var zero taskcore.Task
	var empty taskcore.TaskEvent
	id, ok := strings.CutPrefix(source, "task:")
	if !ok {
		return zero, empty, false
	}
	rootID, n, ok := strings.Cut(id, ":event:")
	seq, err := strconv.ParseInt(n, 10, 64)
	if !ok || err != nil || seq <= 0 || eventID(rootID, seq) != source {
		return zero, empty, false
	}
	root, ok := s.Get(room, rootID)
	if !ok || root.ParentID != "" {
		return zero, empty, false
	}
	e, found := s.core.Event(rootID, seq)
	return root, e, found
}
func (s *Service) SourceTaskID(room, source string) string {
	_, e, ok := s.sourceEvent(room, source)
	if ok && (e.Type == EventDispatched || e.Type == EventFeedback) {
		return e.TaskID
	}
	return ""
}

func (s *Service) projection(root taskcore.Task, e taskcore.TaskEvent, r Roster) (Projection, bool) {
	t, ok := s.Get(r.RoomID, e.TaskID)
	if !ok {
		return Projection{}, false
	}
	p := Projection{ID: eventID(root.ID, e.Seq), RoomID: r.RoomID, TaskID: e.TaskID, SenderID: r.ManagerID, TargetID: e.TargetID, Title: e.Summary, Content: e.Summary, Attempt: e.Attempt}
	switch e.Type {
	case EventDispatched:
		if root.UserPaused || Terminal(root.Status) || root.Status == taskcore.StatusStopping || t.RecoveryRequired || t.Status != taskcore.StatusAssigned || t.DispatchedAt == nil || e.Attempt != t.Attempt || !worker(r, t.AssignedTo) {
			return p, false
		}
		p.Kind = "task_assigned"
		p.Title = t.ID + " · " + t.Title
		p.Content = "已分配任务：" + t.Title
	case EventFeedback:
		// A resumed task must not replay feedback from before its pause.
		if root.UserPaused || !e.CreatedAt.After(root.LastUserPauseAt) {
			return p, false
		}
		if root.ReportStatus == "delivered" || (t.ParentID != "" && (t.Attempt != e.Attempt || t.Status == taskcore.StatusCompleted)) {
			return p, false
		}
		p.Kind, p.TargetID, p.SenderID = "task_feedback", r.ManagerID, e.ActorID
		p.Title = t.ID + " · " + t.Title
		p.Content = "任务状态已更新，等待 Manager 处理：" + t.Title
	case EventPlanned:
		p.Kind, p.TargetID = "task_planned", ""
		p.Content = "已记录任务计划：" + first(root.PlanSummary, root.Title)
	case EventExtended:
		p.Kind, p.TargetID = "task_plan_updated", ""
		p.Content = "已补充子任务：" + e.Summary
	case EventReported:
		if root.ReportStatus == "delivered" {
			return p, false
		}
		p.Kind, p.TargetID = "task_reported", ""
	default:
		return p, false
	}
	return p, true
}

func (s *Service) deliveredFor(room string) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.delivered[room]
	if m == nil {
		m = make(map[string]bool)
		if s.delivered == nil {
			s.delivered = make(map[string]map[string]bool)
		}
		s.delivered[room] = m
	}
	return m
}

// Retry replays stable event IDs, not executions. IM and the participant bridge
// deduplicate those IDs. No task lock is held while invoking the delivery sink.
// Projections already handed to the sink are skipped, so a new report does not
// replay the plan and dispatch history of the whole room.
func (s *Service) RetryDelivery(room string) (deliveryErr error) {
	start := time.Now()
	count := 0
	s.mu.Lock()
	generation := s.deliveryGeneration[room]
	s.mu.Unlock()
	defer func() {
		if deliveryErr == nil {
			s.mu.Lock()
			// A newer replay may have failed while this one was sending. Only
			// clear the marker when this replay still owns the latest generation;
			// otherwise the saved failure would be reported as delivered.
			if s.deliveryGeneration[room] == generation {
				delete(s.pendingDelivery, room)
			}
			s.mu.Unlock()
		}
		if elapsed := time.Since(start); elapsed >= time.Second {
			slog.Warn("room task delivery replay slow", "phase", "message_projection", "room_id", room, "projection_count", count, "duration", elapsed, "failed", deliveryErr != nil)
		}
	}()
	r, err := s.members(room)
	if err != nil {
		return err
	}
	if s.send == nil {
		return nil
	}
	delivered := s.deliveredFor(room)
	for _, root := range s.List(room) {
		if root.ParentID != "" {
			continue
		}
		if root.ReportStatus == "delivered" {
			continue
		}
		for _, e := range s.core.Events(root.ID) {
			p, ok := s.projection(root, e, r)
			if !ok {
				continue
			}
			s.mu.Lock()
			already := delivered[p.ID]
			s.mu.Unlock()
			if already {
				continue
			}
			count++
			if err := s.send(p); err != nil {
				s.mu.Lock()
				s.deliveryGeneration[room]++
				s.pendingDelivery[room] = true
				s.mu.Unlock()
				failure := &DeliveryError{Projection: p, Err: err}
				slog.Error("room task notification delivery failed", "phase", "message_projection", "room_id", p.RoomID, "task_id", p.TaskID, "message_id", p.ID, "participant_id", p.TargetID, "attempt", p.Attempt, "kind", p.Kind, "task_state_saved", true, "duration", time.Since(start), "error", diagnostics.Redact(err.Error()), "action", "retry task delivery; do not rerun work or restart Serve")
				return failure
			}
			s.mu.Lock()
			delivered[p.ID] = true
			s.mu.Unlock()
			if e.Type == EventReported {
				if err := s.core.Mutate(root.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
					a.Root.ReportStatus = "delivered"
					return nil
				}); err != nil {
					s.mu.Lock()
					delete(delivered, p.ID)
					// Marking the report delivered failed after the notification
					// was sent. Treat it as a failed delivery generation too, so an
					// older replay cannot clear the retry marker.
					s.deliveryGeneration[room]++
					s.pendingDelivery[room] = true
					s.mu.Unlock()
					return err
				}
			}
		}
	}
	return nil
}

// ResolveProjection derives identity from the durable ledger, never event-shaped
// text or a model-selected session ID.
func (s *Service) ResolveProjection(room, messageID, kind, target string) (string, bool) {
	r, err := s.members(room)
	if err != nil {
		return "", false
	}
	root, e, found := s.sourceEvent(room, messageID)
	if !found {
		return "", false
	}
	p, ok := s.projection(root, e, r)
	return p.TaskID, ok && p.Kind == kind && p.TargetID == target
}

// ResolveMention validates an explicitly selected task. A room message with no
// task selection remains ordinary chat; never guess the agent's newest task.
func (s *Service) ResolveMention(room, id, target string) (string, bool) {
	r, err := s.members(room)
	if err != nil {
		return "", false
	}
	t, ok := s.Get(room, id)
	if !ok {
		return "", false
	}
	if target == r.ManagerID {
		return t.ID, true
	}
	return t.ID, t.ParentID != "" && worker(r, target) && t.AssignedTo == target && t.DispatchedAt != nil && running(t)
}
