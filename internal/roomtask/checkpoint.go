package roomtask

import (
	"errors"
	"log/slog"
	"strings"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/taskcore"
)

// Checkpoint receives serialized cumulative progress for one admitted turn.
// Persist deltas with the root and child in one existing snapshot, without
// generating delivery events. An old dispatch may never replace a newer note.
func (g *DispatchGuard) Checkpoint(p contract.WorkerCheckpoint, final bool) *contract.TurnError {
	s := g.svc
	s.mu.Lock()
	defer s.mu.Unlock()
	tools, tokens := max(0, p.Tools-g.savedTools), max(0, p.Tokens-g.savedTokens)
	// Batch routine writes, but flush every native attempt before recovery.
	if !final && tools < 10 && tokens < 1_000_000 {
		return nil
	}
	if tools == 0 && tokens == 0 && p.Note == "" && p.Completed == g.savedCompleted && p.Pending == g.savedPending {
		return nil
	}
	err := s.core.Mutate(g.parent, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, g.id)
		if t == nil || t.RoomID != g.room {
			return errors.New("worker task unavailable")
		}
		a.Root.WorkerTools += tools
		a.Root.WorkerTokens += tokens
		t.WorkerTools += tools
		t.WorkerTokens += tokens
		if t.Attempt == g.attempt && t.AssignedTo == g.actor && !t.RecoveryRequired {
			if t.CheckpointTurn != string(p.TurnID) || t.CheckpointAttempt != g.attempt {
				t.CheckpointNote = ""
			}
			t.CheckpointTurn, t.CheckpointAttempt = string(p.TurnID), g.attempt
			t.CheckpointStep = diagnostics.Redact(p.Step)
			t.CheckpointCompleted, t.CheckpointPending = p.Completed, p.Pending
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
	g.savedCompleted, g.savedPending = p.Completed, p.Pending
	g.savedTools += tools
	g.savedTokens += tokens
	return nil
}
