package llm

import (
	"context"
	"testing"

	"csgclaw/internal/diagnostics"
)

func TestTurnFailureIsolatedAcrossSessionsAndReconnects(t *testing.T) {
	var first, second TurnFailure
	turn, cancel := context.WithCancel(first.WithContext(t.Context()))
	defer cancel()
	a := WithTurnFailure(t.Context(), turn)
	b := WithTurnFailure(t.Context(), second.WithContext(t.Context()))
	beginTurnRequest(a, "a")
	beginTurnRequest(b, "b")
	fail := func(ctx context.Context, id string) {
		recordTurnFailure(ctx, diagnostics.ModelRequestStatus{RequestID: id, State: "failed", HTTPStatus: 429})
	}
	fail(a, "a")
	fail(b, "b")
	if first.Latest().RequestID != "a" || second.Latest().RequestID != "b" {
		t.Fatal("model failures crossed sessions")
	}
	beginTurnRequest(a, "reconnect")
	fail(a, "a")
	cancel()
	stale := WithTurnFailure(t.Context(), turn)
	beginTurnRequest(stale, "stale")
	fail(stale, "stale")
	if first.Latest().State != "" || second.Latest().RequestID != "b" {
		t.Fatal("late failure survived a successful reconnect or cancellation")
	}
}
