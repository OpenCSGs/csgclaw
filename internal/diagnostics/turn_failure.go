package diagnostics

import (
	"context"
	"sync"
)

type turnFailureKey struct{}

// TurnFailure follows one streaming session turn without enabling transcript
// recording. A new model request supersedes the previous failure, including
// when a reconnect succeeds or an older request finishes late.
type TurnFailure struct {
	mu        sync.Mutex
	requestID string
	status    ModelRequestStatus
}

func (f *TurnFailure) WithContext(ctx context.Context) context.Context {
	if f == nil {
		return ctx
	}
	return context.WithValue(ctx, turnFailureKey{}, f)
}

func TurnFailureFrom(ctx context.Context) *TurnFailure {
	if ctx == nil {
		return nil
	}
	f, _ := ctx.Value(turnFailureKey{}).(*TurnFailure)
	return f
}

func (f *TurnFailure) Begin(id string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.requestID, f.status = id, ModelRequestStatus{}
	f.mu.Unlock()
}

func (f *TurnFailure) Record(status ModelRequestStatus) {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.requestID == status.RequestID {
		f.status = status
	}
	f.mu.Unlock()
}

// ResolveNative publishes only the confirmed native turn's final snapshot.
func (f *TurnFailure) ResolveNative(native *TurnFailure) {
	if f == nil {
		return
	}
	status := native.Latest()
	f.mu.Lock()
	f.requestID, f.status = "", status
	f.mu.Unlock()
}

func (f *TurnFailure) Latest() ModelRequestStatus {
	if f == nil {
		return ModelRequestStatus{}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}
