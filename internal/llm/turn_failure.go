package llm

import (
	"context"
	"sync"

	"csgclaw/internal/diagnostics"
)

type turnFailureKey struct{}

// TurnFailure follows one streaming session turn without enabling transcript
// recording. A new model request supersedes the previous failure, including
// when a reconnect succeeds or an older request finishes late.
type TurnFailure struct {
	mu        sync.Mutex
	requestID string
	status    diagnostics.ModelRequestStatus
}

func (f *TurnFailure) WithContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnFailureKey{}, f)
}

// WithTurnFailure copies only the observer from a verified native turn.
// The model proxy retains its own request identity and cancellation.
func WithTurnFailure(ctx, turn context.Context) context.Context {
	if turn != nil && turn.Err() == nil {
		if f, ok := turn.Value(turnFailureKey{}).(*TurnFailure); ok {
			return f.WithContext(ctx)
		}
	}
	return ctx
}

func beginTurnRequest(ctx context.Context, id string) {
	if f, ok := ctx.Value(turnFailureKey{}).(*TurnFailure); ok {
		f.mu.Lock()
		f.requestID, f.status = id, diagnostics.ModelRequestStatus{}
		f.mu.Unlock()
	}
}

func recordTurnFailure(ctx context.Context, status diagnostics.ModelRequestStatus) {
	if f, ok := ctx.Value(turnFailureKey{}).(*TurnFailure); ok {
		f.mu.Lock()
		if f.requestID == status.RequestID {
			f.status = status
		}
		f.mu.Unlock()
	}
}

func (f *TurnFailure) Latest() diagnostics.ModelRequestStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}
