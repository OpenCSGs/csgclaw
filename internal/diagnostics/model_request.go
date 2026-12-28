package diagnostics

import (
	"context"
	"encoding/json"
	"time"
)

const modelRequestEvent = "llm.model_request_status"

// ModelRequestStatus carries bounded failure and recovery information to the
// transcript. Details is user-facing guidance, never raw provider or transport
// text. The upstream response is captured separately in diagnostics.
type ModelRequestStatus struct {
	sequence              uint64
	State                 string     `json:"state"`
	Category              string     `json:"category"`
	Source                string     `json:"source"`
	RequestID             string     `json:"request_id"`
	GatewayRequestID      string     `json:"gateway_request_id,omitempty"`
	Code                  string     `json:"code,omitempty"`
	HTTPStatus            int        `json:"http_status,omitempty"`
	Details               string     `json:"details,omitempty"`
	Attempt               int        `json:"attempt,omitempty"`
	MaxAttempts           int        `json:"max_attempts,omitempty"`
	RetryAt               *time.Time `json:"retry_at,omitempty"`
	RetryAfterSeconds     int64      `json:"retry_after_seconds,omitempty"`
	RetryWaitLimitSeconds int64      `json:"retry_wait_limit_seconds,omitempty"`
	RetryBudgetSeconds    int64      `json:"retry_budget_seconds,omitempty"`
	At                    time.Time  `json:"-"`
}

// Before preserves the event time of late native notifications and uses
// the record's capture sequence to order events within one coarse clock tick.
func (s ModelRequestStatus) Before(next ModelRequestStatus) bool {
	return s.At.Before(next.At) || s.At.Equal(next.At) && s.sequence < next.sequence
}

func ReportModelRequest(ctx context.Context, status ModelRequestStatus) {
	Capture(ctx, modelRequestEvent, status)
}

// ObserveModelRequest connects a live transcript to its exact diagnostic
// record. Early native events are replayed when the native turn binds.
func (r *Record) ObserveModelRequest(observer func(ModelRequestStatus)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.modelRequestObserver = observer
	latest := r.modelRequestStatus
	r.mu.Unlock()
	if observer != nil && latest != nil {
		observer(*latest)
	}
}

func (r *Record) updateModelRequest(entry ContextEntry) {
	var status ModelRequestStatus
	if json.Unmarshal(entry.Data, &status) != nil {
		return
	}
	status.At, status.sequence = entry.At, entry.Sequence
	r.mu.Lock()
	if r.modelRequestStatus != nil && !r.modelRequestStatus.Before(status) {
		r.mu.Unlock()
		return
	}
	r.modelRequestStatus = &status
	observe := r.modelRequestObserver
	r.mu.Unlock()
	if observe != nil {
		observe(status)
	}
}

// StreamRetry records an actual runtime reconnect. A new HTTP request ID is
// allocated on each reconnect, so retain the failed ID for the UI history.
func (r *Record) StreamRetry(attempt, limit int) {
	if r == nil || attempt < 1 || attempt > limit {
		return
	}
	r.mu.Lock()
	last := r.modelRequestStatus
	if last == nil || last.State != "failed" {
		r.mu.Unlock()
		return
	}
	status := *last
	now := time.Now().UTC()
	if attempt == 1 || r.streamRetryStart.IsZero() {
		r.streamRetryStart = now
	}
	status.State, status.Attempt, status.MaxAttempts, status.RetryAt = "retrying", attempt, limit, &now
	r.streamRetry = &status
	r.mu.Unlock()
	r.Capture(modelRequestEvent, status)
}

func (r *Record) StreamRetryStart() time.Time {
	if r == nil {
		return time.Time{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.streamRetry == nil {
		return time.Time{}
	}
	return r.streamRetryStart
}

// FinishStreamRetry links a replacement response to the reconnect that
// scheduled it. Headers alone do not establish that the stream recovered.
func (r *Record) FinishStreamRetry(failure *ModelRequestStatus) {
	if r == nil {
		return
	}
	r.mu.Lock()
	pending := r.streamRetry
	r.streamRetry = nil
	if failure == nil {
		r.streamRetryStart = time.Time{}
	}
	r.mu.Unlock()
	if pending == nil {
		return
	}
	status := *pending
	status.State, status.RetryAt = "recovered", nil
	if failure != nil {
		status = *failure
		status.RequestID = pending.RequestID
	}
	r.Capture(modelRequestEvent, status)
}

// LatestModelRequest returns a snapshot without replacing the UI observer.
func (r *Record) LatestModelRequest() ModelRequestStatus {
	if r == nil {
		return ModelRequestStatus{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.modelRequestStatus == nil {
		return ModelRequestStatus{}
	}
	return *r.modelRequestStatus
}
