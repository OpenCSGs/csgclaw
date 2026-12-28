package diagnostics

import "testing"

func TestTurnFailureIsolatedAcrossSessionsAndReconnects(t *testing.T) {
	var first, second TurnFailure
	a := TurnFailureFrom(first.WithContext(t.Context()))
	b := TurnFailureFrom(second.WithContext(t.Context()))
	a.Begin("a")
	b.Begin("b")
	a.Record(ModelRequestStatus{RequestID: "a", State: "failed", HTTPStatus: 429})
	b.Record(ModelRequestStatus{RequestID: "b", State: "failed", HTTPStatus: 429})
	if first.Latest().RequestID != "a" || second.Latest().RequestID != "b" {
		t.Fatal("model failures crossed sessions")
	}
	a.Begin("reconnect")
	a.Record(ModelRequestStatus{RequestID: "a", State: "failed", HTTPStatus: 429})
	if first.Latest().State != "" || second.Latest().RequestID != "b" {
		t.Fatal("late failure survived a successful reconnect")
	}
}
