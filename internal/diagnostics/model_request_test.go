package diagnostics

import (
	"encoding/json"
	"testing"
	"time"
)

func TestModelRequestProgressWithIdenticalClockTicks(t *testing.T) {
	s := New("")
	r := s.Begin("room", "source", "", "agent", "turn")
	at := time.Unix(1790000000, 0).UTC()
	var seen []ModelRequestStatus
	r.ObserveModelRequest(func(status ModelRequestStatus) { seen = append(seen, status) })
	report := func(state string, seq uint64, when time.Time) {
		payload, err := json.Marshal(ModelRequestStatus{RequestID: "fixture", State: state})
		if err != nil {
			t.Fatal(err)
		}
		r.updateModelRequest(ContextEntry{At: when, Kind: modelRequestEvent, Sequence: seq, Data: payload})
	}
	report("queued", 1, at)
	report("dispatched", 2, at)
	report("retrying", 3, at)
	report("recovered", 4, at)
	report("failed", 3, at)
	report("failed", 5, at.Add(-time.Millisecond))
	if len(seen) != 4 || seen[1].State != "dispatched" || seen[3].State != "recovered" {
		t.Fatalf("lost or reordered status: %+v", seen)
	}
}
