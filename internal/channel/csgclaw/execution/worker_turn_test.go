package execution

import (
	"testing"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/channel"
	"csgclaw/internal/roomtask"
)

func TestReportWorkerTurnEndSubmitsSuccessfulOutput(t *testing.T) {
	var got []roomtask.WorkerTurnEnd
	a := &Adapter{workerTurnEnd: func(end roomtask.WorkerTurnEnd) error {
		got = append(got, end)
		return nil
	}}
	turn := channel.TurnContext{
		RoomID: "room-a", TaskID: "task-a", ParticipantID: "pt-dev", TaskAttempt: 1,
	}

	a.reportWorkerTurnEnd(turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "page.html"}, false)

	if len(got) != 1 {
		t.Fatalf("successful worker turn reported %d outcomes, want 1", len(got))
	}
	if !got[0].Succeeded || got[0].Stopped {
		t.Fatalf("outcome = %+v, want succeeded", got[0])
	}
	if got[0].Result != "page.html" {
		t.Fatalf("result = %q, want page.html", got[0].Result)
	}
}

func TestReportWorkerTurnEndKeepsFailureAndStopSemantics(t *testing.T) {
	tests := []struct {
		name    string
		result  agentengine.TurnResult
		stopped bool
		check   func(t *testing.T, end roomtask.WorkerTurnEnd)
	}{
		{
			name:   "failed",
			result: agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: "runtime_failed", Message: "boom"}},
			check: func(t *testing.T, end roomtask.WorkerTurnEnd) {
				if end.Succeeded || end.Stopped || end.Failure == "" {
					t.Fatalf("outcome = %+v, want failure", end)
				}
			},
		},
		{
			name:   "canceled with partial output",
			result: agentengine.TurnResult{Status: agentengine.TurnCanceled, Output: "partial", Error: &agentengine.TurnError{Code: "canceled", Message: "turn interrupted"}},
			check: func(t *testing.T, end roomtask.WorkerTurnEnd) {
				if end.Succeeded || end.Stopped || end.Result != "" || end.Failure == "" {
					t.Fatalf("outcome = %+v, want failure without partial result", end)
				}
			},
		},
		{
			name:   "unexpected status",
			result: agentengine.TurnResult{Status: agentengine.TurnStatus("unknown"), Output: "partial"},
			check: func(t *testing.T, end roomtask.WorkerTurnEnd) {
				if end.Succeeded || end.Stopped || end.Result != "" || end.Failure == "" {
					t.Fatalf("outcome = %+v, want failure for unknown status", end)
				}
			},
		},
		{
			name:    "stopped",
			result:  agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "partial"},
			stopped: true,
			check: func(t *testing.T, end roomtask.WorkerTurnEnd) {
				if !end.Stopped || end.Succeeded {
					t.Fatalf("outcome = %+v, want stopped", end)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var got []roomtask.WorkerTurnEnd
			a := &Adapter{workerTurnEnd: func(end roomtask.WorkerTurnEnd) error {
				got = append(got, end)
				return nil
			}}
			a.reportWorkerTurnEnd(channel.TurnContext{RoomID: "room-a", TaskID: "task-a", ParticipantID: "pt-dev", TaskAttempt: 1}, test.result, test.stopped)
			if len(got) != 1 {
				t.Fatalf("reported %d outcomes, want 1", len(got))
			}
			test.check(t, got[0])
		})
	}
}
