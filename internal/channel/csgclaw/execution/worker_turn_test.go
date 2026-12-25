package execution

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/channel"
	"csgclaw/internal/roomtask"
)

type completeErrorRenderer struct{ err error }

func (*completeErrorRenderer) Emit(context.Context, channel.TurnContext, agentengine.TurnEvent) error {
	return nil
}

func (r *completeErrorRenderer) Complete(context.Context, channel.TurnContext, agentengine.TurnResult) error {
	return r.err
}

func TestReportWorkerTurnEndSubmitsSuccessfulOutput(t *testing.T) {
	var got []roomtask.WorkerTurnEnd
	a := &Adapter{workerTurnEnd: func(end roomtask.WorkerTurnEnd) error {
		got = append(got, end)
		return nil
	}}
	turn := channel.TurnContext{
		RoomID: "room-a", TaskID: "task-a", ParticipantID: "pt-dev", TaskAttempt: 1,
	}

	a.reportWorkerTurnEnd(turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "page.html"}, false, time.Time{})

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

func TestReportWorkerTurnEndKeepsFileOnlyDeliverable(t *testing.T) {
	var got []roomtask.WorkerTurnEnd
	a := &Adapter{workerTurnEnd: func(end roomtask.WorkerTurnEnd) error {
		got = append(got, end)
		return nil
	}}
	turn := channel.TurnContext{
		RoomID: "room-a", TaskID: "task-a", ParticipantID: "pt-dev", TaskAttempt: 1,
	}

	a.reportWorkerTurnEnd(turn, agentengine.TurnResult{
		Status: agentengine.TurnSucceeded,
		Files: []agentengine.OutputFile{{OutputFileMetadata: contract.OutputFileMetadata{
			ID: "file-report", Name: "report.pdf", MediaType: "application/pdf",
		}}},
	}, false, time.Time{})

	if len(got) != 1 || !got[0].Succeeded {
		t.Fatalf("outcome = %+v, want one successful file delivery", got)
	}
	if !strings.Contains(got[0].Result, "report.pdf") || !strings.Contains(got[0].Result, "file-report") {
		t.Fatalf("file-only result = %q, want the delivered file reference", got[0].Result)
	}
}

func TestCompleteDegradesSuccessfulTurnWhenDeliveryFails(t *testing.T) {
	a := &Adapter{renderer: &completeErrorRenderer{err: errors.New("room store unavailable")}}

	outcome, err := a.complete(context.Background(), channel.TurnContext{RoomID: "room-a"}, agentengine.TurnResult{
		Status: agentengine.TurnSucceeded,
		Output: "page.html",
	})
	if err != nil {
		t.Fatalf("complete() error = %v, want the failure reflected in the result", err)
	}
	if outcome.Result.Status != agentengine.TurnFailed {
		t.Fatalf("status = %q, want failed when the final message was not delivered", outcome.Result.Status)
	}
	if outcome.Result.Output != "page.html" {
		t.Fatalf("output = %q, want the delivered work preserved for review", outcome.Result.Output)
	}
	if outcome.Result.Error == nil || !strings.Contains(outcome.Result.Error.Message, "room store unavailable") {
		t.Fatalf("error = %+v, want the delivery failure", outcome.Result.Error)
	}
}

func TestReportWorkerTurnEndKeepsDeliverableOnFailedTurn(t *testing.T) {
	var got []roomtask.WorkerTurnEnd
	a := &Adapter{workerTurnEnd: func(end roomtask.WorkerTurnEnd) error {
		got = append(got, end)
		return nil
	}}
	turn := channel.TurnContext{RoomID: "room-a", TaskID: "task-a", ParticipantID: "pt-dev", TaskAttempt: 1}

	a.reportWorkerTurnEnd(turn, agentengine.TurnResult{
		Status: agentengine.TurnFailed,
		Output: "page.html",
		Error:  &agentengine.TurnError{Code: "runtime_failed", Message: "deliver turn result: boom"},
	}, false, time.Time{})

	if len(got) != 1 || got[0].Succeeded {
		t.Fatalf("outcome = %+v, want one failed turn", got)
	}
	if got[0].Result != "page.html" {
		t.Fatalf("result = %q, want the deliverable preserved for Manager review", got[0].Result)
	}
	if !strings.Contains(got[0].Failure, "deliver turn result") {
		t.Fatalf("failure = %q, want the delivery error", got[0].Failure)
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
			a.reportWorkerTurnEnd(channel.TurnContext{RoomID: "room-a", TaskID: "task-a", ParticipantID: "pt-dev", TaskAttempt: 1}, test.result, test.stopped, time.Time{})
			if len(got) != 1 {
				t.Fatalf("reported %d outcomes, want 1", len(got))
			}
			test.check(t, got[0])
		})
	}
}

func TestUnverifiedWorkerSuccessPreservesRecovery(t *testing.T) {
	for _, mode := range []string{"answer", "question", "delivery failure"} {
		t.Run(mode, func(t *testing.T) {
			var reports []roomtask.WorkerTurnEnd
			a := &Adapter{workerTurnEnd: func(end roomtask.WorkerTurnEnd) error {
				reports = append(reports, end)
				return nil
			}}
			turn := channel.TurnContext{RoomID: "room", TaskID: "task", ParticipantID: "dev", TaskAttempt: 1}
			result := agentengine.TurnResult{Status: agentengine.TurnSucceeded, WorkerRecoveryRequired: true, Output: "done"}
			if mode == "question" {
				result.Interactions = []contract.InteractionRequest{{ID: "ask"}}
			}
			if mode == "delivery failure" {
				a.renderer = &completeErrorRenderer{err: errors.New("offline")}
				outcome, err := a.complete(t.Context(), turn, result)
				if err != nil {
					t.Fatal(err)
				}
				result = outcome.Result
			}
			a.reportWorkerTurnEnd(turn, result, false, time.Time{})
			if len(reports) != 1 || !reports[0].RecoveryRequired || reports[0].Succeeded || reports[0].Failure == "" {
				t.Fatalf("unsafe report: %+v", reports)
			}
		})
	}
}
