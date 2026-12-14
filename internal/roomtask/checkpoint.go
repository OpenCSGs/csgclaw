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

func exhausted(t taskcore.Task) bool {
	return t.WorkerToolLimit > 0 && t.WorkerTools >= t.WorkerToolLimit || t.WorkerTokenLimit > 0 && t.WorkerTokens >= t.WorkerTokenLimit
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
	tools, tokens := max(0, p.Tools-g.savedTools), max(0, p.Tokens-g.savedTokens)
	parent, ok := g.svc.Get(g.room, g.parent)
	if !ok {
		return &contract.TurnError{Code: contract.ErrorRuntimeInterrupted, Message: "parent task unavailable"}
	}
	budgetError := &contract.TurnError{Code: contract.ErrorTaskBudget, Message: ErrWorkerBudget.Error()}
	if !final && tools < 10 && tokens < 1_000_000 && (parent.WorkerToolLimit == 0 || tools < parent.WorkerToolLimit-parent.WorkerTools) && (parent.WorkerTokenLimit == 0 || tokens < parent.WorkerTokenLimit-parent.WorkerTokens) {
		return nil
	}
	if tools == 0 && tokens == 0 && p.Note == "" {
		if exhausted(parent) {
			return budgetError
		}
		return nil
	}
	limit := false
	err := g.svc.core.Mutate(g.parent, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, g.id)
		if t == nil || t.RoomID != g.room {
			return errors.New("worker task unavailable")
		}
		setBudget(&a.Root, len(a.Children))
		a.Root.WorkerTools += tools
		a.Root.WorkerTokens += tokens
		limit = exhausted(a.Root)
		t.WorkerTools += tools
		t.WorkerTokens += tokens
		if t.Attempt == g.attempt && t.AssignedTo == g.actor && !t.RecoveryRequired {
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
	g.savedTools += tools
	g.savedTokens += tokens
	if limit {
		return budgetError
	}
	return nil
}
