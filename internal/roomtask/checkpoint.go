package roomtask

import (
	"errors"
	"log/slog"
	"strings"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/taskcore"
)

const (
	WorkerToolsPerTurn  = 80
	WorkerTokensPerTurn = 8_000_000
)

var ErrWorkerBudget = errors.New("parent task worker budget exhausted; review saved progress before starting a new goal")

type workerUsage struct{ tools, tokens int64 }

func (u workerUsage) exhausts(t *taskcore.Task) bool {
	return t.WorkerToolLimit > 0 && u.tools >= t.WorkerToolLimit-t.WorkerTools ||
		t.WorkerTokenLimit > 0 && u.tokens >= t.WorkerTokenLimit-t.WorkerTokens
}

// Allow an initial pass and a revision per planned child. Subsequent attempts
// draw from the same pool. A legacy plan gets its pool on first use.
func setBudget(root *taskcore.Task, children int) {
	slots := int64(children) * 2
	root.WorkerToolLimit = max(root.WorkerToolLimit, slots*WorkerToolsPerTurn)
	root.WorkerTokenLimit = max(root.WorkerTokenLimit, slots*WorkerTokensPerTurn)
}

// Checkpoint receives serialized cumulative progress for one admitted turn.
// Persist deltas with the root and child in one existing snapshot, without
// generating delivery events. An old dispatch may never replace a newer note.
func (g *DispatchGuard) Checkpoint(p contract.WorkerCheckpoint, final bool) *contract.TurnError {
	// Serialize admission and the transfer from pending to persisted usage with Dispatch.
	s := g.svc
	s.mu.Lock()
	defer s.mu.Unlock()
	tools, tokens := max(g.pending.tools, p.Tools-g.savedTools), max(g.pending.tokens, p.Tokens-g.savedTokens)
	parent, ok := s.Get(g.room, g.parent)
	if !ok {
		return &contract.TurnError{Code: contract.ErrorRuntimeInterrupted, Message: "parent task unavailable"}
	}
	budgetError := &contract.TurnError{Code: contract.ErrorTaskBudget, Message: ErrWorkerBudget.Error()}
	total := s.pendingUsage[g.parent]
	total.tools += tools - g.pending.tools
	total.tokens += tokens - g.pending.tokens
	g.pending = workerUsage{tools, tokens}
	if total != (workerUsage{}) {
		if s.pendingUsage == nil {
			s.pendingUsage = make(map[string]workerUsage)
		}
		s.pendingUsage[g.parent] = total
	}
	limit := total.exhausts(&parent)
	if !final && tools < 10 && tokens < 1_000_000 && !limit {
		return nil
	}
	if tools == 0 && tokens == 0 && p.Note == "" {
		if limit {
			return budgetError
		}
		return nil
	}
	total.tools -= tools
	total.tokens -= tokens
	err := s.core.Mutate(g.parent, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, g.id)
		if t == nil || t.RoomID != g.room {
			return errors.New("worker task unavailable")
		}
		setBudget(&a.Root, len(a.Children))
		a.Root.WorkerTools += tools
		a.Root.WorkerTokens += tokens
		limit = total.exhausts(&a.Root)
		t.WorkerTools += tools
		t.WorkerTokens += tokens
		if t.Attempt == g.attempt && t.AssignedTo == g.actor && !t.RecoveryRequired {
			if t.CheckpointTurn != string(p.TurnID) || t.CheckpointAttempt != g.attempt {
				t.CheckpointNote = ""
			}
			t.CheckpointTurn, t.CheckpointAttempt = string(p.TurnID), g.attempt
			t.CheckpointStep = diagnostics.Redact(p.Step)
			if note := strings.TrimSpace(p.Note); note != "" {
				t.CheckpointNote = diagnostics.Redact(note)
			}
		}
		return nil
	})
	if err != nil {
		slog.Error("save room worker checkpoint", "task_id", g.id, "attempt", g.attempt, "error", diagnostics.Redact(err.Error()))
		return &contract.TurnError{Code: contract.ErrorRuntimeFailed, Message: "failed to save task progress; verify existing work before retrying"}
	}
	if total == (workerUsage{}) {
		delete(s.pendingUsage, g.parent)
	} else {
		s.pendingUsage[g.parent] = total
	}
	g.pending = workerUsage{}
	g.savedTools += tools
	g.savedTokens += tokens
	if limit {
		return budgetError
	}
	return nil
}
