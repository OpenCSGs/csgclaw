package scheduledtask

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/taskcore"
)

func scheduledSourceTaskID(source string) string {
	if strings.HasPrefix(source, "continuation:") {
		separator := strings.LastIndex(source, ":")
		if separator <= len("continuation:") {
			return ""
		}
		source = source[separator+1:]
	}
	if !strings.HasPrefix(source, "agent-task-task-scheduled-run-") || !strings.HasSuffix(source, "-created") {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(source, "agent-task-"), "-created")
}

// BeginScheduledTurn replays any pending result before admitting a continuation.
func (s *Service) BeginScheduledTurn(room, source, agentID string) (bool, error) {
	id := scheduledSourceTaskID(source)
	if id == "" {
		if strings.HasPrefix(source, "continuation:") {
			return false, fmt.Errorf("invalid scheduled continuation")
		}
		return true, nil
	}
	handler, ok := s.agentTask.(scheduledTurnHandler)
	if !ok {
		return false, fmt.Errorf("scheduled turn handler is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.retryScheduledOutcomeLocked(id); err != nil {
		return false, err
	}
	return handler.BeginScheduledTurn(room, source, agentID)
}

func (s *Service) RecoverScheduledWait(room, source, agentID, continuationID string) error {
	id := scheduledSourceTaskID(source)
	if id == "" {
		return fmt.Errorf("invalid scheduled source")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.retryScheduledOutcomeLocked(id); err != nil {
		return err
	}
	handler, ok := s.agentTask.(interface {
		RecoverScheduledWait(string, string, string, string) error
	})
	if !ok {
		return fmt.Errorf("scheduled wait recovery is unavailable")
	}
	return handler.RecoverScheduledWait(room, source, agentID, continuationID)
}

// EndScheduledTurn journals the outcome before applying it to the task store.
func (s *Service) EndScheduledTurn(room, source, agentID, outcome, summary string) error {
	id := scheduledSourceTaskID(source)
	if id == "" {
		return nil
	}
	if outcome != "waiting" && outcome != "completed" && outcome != "failed" {
		return fmt.Errorf("invalid scheduled turn outcome")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.retryScheduledOutcomeLocked(id); err != nil {
		return err
	}
	matched := false
	for _, t := range s.agentTask.List() {
		if t.ID == id && t.CreatedBy == schedulerCreatedBy && t.AssignmentType == taskcore.AssignmentTypeAgent && t.AssignmentID == agent.CanonicalID(agentID) && t.RoomID == room {
			matched = true
			break
		}
	}
	if !matched {
		return taskcore.ErrTaskNotFound
	}
	index := -1
	for i := range s.state.Runs {
		if s.state.Runs[i].TaskID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Errorf("scheduled run for task %s not found", id)
	}
	pending := PendingOutcome{RoomID: room, AgentID: agentID, Outcome: outcome, Summary: summary}
	s.pendingOutcomes[id] = pending
	err := s.retryScheduledOutcomeLocked(id)
	if err != nil {
		// If the journal itself is unavailable, the task store may still be
		// writable. A committed task outcome is already durable and needs no
		// journal. If both stores fail, retain the outcome in memory for retry.
		if _, unjournaled := s.pendingOutcomes[id]; unjournaled {
			if handler, ok := s.agentTask.(scheduledTurnHandler); ok {
				if directErr := handler.EndScheduledTurn(room, source, agentID, outcome, summary); directErr == nil {
					delete(s.pendingOutcomes, id)
					return nil
				} else {
					return errors.Join(err, directErr)
				}
			}
		}
	}
	return err
}

func (s *Service) retryScheduledOutcomes() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.retryScheduledOutcomesLocked(); err != nil {
		slog.Warn("scheduled task outcome retry failed", "error", err)
	}
}

func (s *Service) retryScheduledOutcomesLocked() error {
	ids := make(map[string]struct{})
	for id := range s.pendingOutcomes {
		ids[id] = struct{}{}
	}
	for _, run := range s.state.Runs {
		if run.PendingOutcome != nil {
			ids[run.TaskID] = struct{}{}
		}
	}
	var result error
	for id := range ids {
		if err := s.retryScheduledOutcomeLocked(id); err != nil {
			result = errors.Join(result, fmt.Errorf("task %s: %w", id, err))
		}
	}
	return result
}

func (s *Service) retryScheduledOutcomeLocked(id string) error {
	handler, ok := s.agentTask.(scheduledTurnHandler)
	if !ok {
		return nil
	}
	if pending, exists := s.pendingOutcomes[id]; exists {
		next := cloneServiceState(s.state)
		found := false
		for i := range next.Runs {
			if next.Runs[i].TaskID == id {
				next.Runs[i].PendingOutcome = &pending
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("scheduled run for task %s not found", id)
		}
		if err := s.store.Save(next); err != nil {
			return err
		}
		s.state = next
		delete(s.pendingOutcomes, id)
	}
	for i, run := range s.state.Runs {
		if run.TaskID != id || run.PendingOutcome == nil {
			continue
		}
		p := run.PendingOutcome
		if err := handler.EndScheduledTurn(p.RoomID, "agent-task-"+run.TaskID+"-created", p.AgentID, p.Outcome, p.Summary); err != nil {
			return err
		}
		next := cloneServiceState(s.state)
		next.Runs[i].PendingOutcome = nil
		if err := s.store.Save(next); err != nil {
			return err
		}
		s.state = next
	}
	return nil
}
