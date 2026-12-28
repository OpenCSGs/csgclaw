package contract

import (
	"context"
	"errors"
)

// ErrNoActiveTurn means the runtime rejected guidance because the target turn
// had already finished (Codex -32600). Callers must fall back to queueing.
var ErrNoActiveTurn = errors.New("no active turn")

// ErrStaleTurn means the turn the caller observed is no longer the turn that
// owns this conversation scope. It is a caller-side binding failure rather than
// a runtime rejection: the guidance was never sent, so callers must fall back to
// the normal send path instead of reporting a runtime error.
var ErrStaleTurn = errors.New("steer target turn is no longer active")

// ErrTurnNotSteerable means the active turn cannot accept guidance, such as a
// Codex compaction turn (ActiveTurnNotSteerable, -32603). Callers must not
// retry it as a normal turn; the user should queue instead.
var ErrTurnNotSteerable = errors.New("active turn does not accept guidance")

// ErrSteerUncertain means the runtime did not answer before the steer timeout.
// The app-server may already have accepted the guidance, so callers must not
// silently retry it as if it had failed; surface the uncertainty to the user.
var ErrSteerUncertain = errors.New("steer result is unknown")

// ErrSteerUnsupported means the runtime does not expose turn/steer at all
// (-32601). The guidance was not delivered; callers must fall back to the
// normal send path instead of waiting for an acknowledgement.
var ErrSteerUnsupported = errors.New("runtime does not support mid-turn guidance")

// TurnInputUpdates offers coalescible text updates while a turn is running.
// Latest returns an empty text when there is no update after the supplied sequence.
// LatestSteer carries user guidance that must join the current turn rather than
// start a new one. SteerDone reports whether the runtime accepted that guidance.
// A runtime may leave the updates unread if it cannot accept input mid-turn.
type TurnInputUpdates struct {
	// WorkerStalled is advisory. It never cancels work or consumes user guidance.
	WorkerStalled <-chan struct{}
	Ready         <-chan struct{}
	Latest        func(after uint64) (through uint64, text string)
	LatestSteer   func(after uint64) (through uint64, text string)
	SteerDone     func(through uint64, err error)
}

type turnInputUpdatesKey struct{}

func WithTurnInputUpdates(ctx context.Context, updates TurnInputUpdates) context.Context {
	return context.WithValue(ctx, turnInputUpdatesKey{}, updates)
}

func TurnInputUpdatesFromContext(ctx context.Context) TurnInputUpdates {
	updates, _ := ctx.Value(turnInputUpdatesKey{}).(TurnInputUpdates)
	return updates
}
