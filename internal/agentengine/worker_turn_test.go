package agentengine

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelusage"
)

type workerFixture struct {
	conversationRuntimeAdapter
	run func(context.Context, TurnRequest, EventSink) TurnResult
}

func (f workerFixture) Run(ctx context.Context, r TurnRequest, s EventSink) TurnResult {
	return f.run(ctx, r, s)
}

func workerExit() TurnResult {
	return TurnResult{Status: TurnFailed, Dispatched: true, Error: &TurnError{Code: contract.ErrorRuntimeExited, Message: "crash"}}
}

func TestCancelReportsUnconfirmedRuntimeStop(t *testing.T) {
	started := make(chan struct{})
	rt := workerFixture{run: func(ctx context.Context, _ TurnRequest, _ EventSink) TurnResult {
		close(started)
		<-ctx.Done()
		return TurnResult{Status: TurnCanceled, Dispatched: true, StopUnconfirmed: true}
	}}
	engine := New(nil)
	engine.runtimes = directConversationResolver{runtime: rt}
	conv := engine.Conversations("agent-a")
	req := testWorkerRequest()
	req.Worker = nil
	done := make(chan TurnResult, 1)
	go func() { done <- conv.Run(t.Context(), req, nil) }()
	<-started
	if err := conv.Cancel(t.Context(), req.ConversationKey, req.ID); contract.ErrorCodeOf(err) != contract.ErrorRuntimeInterrupted {
		t.Fatalf("stop returned %v", err)
	}
	if result := <-done; !result.StopUnconfirmed {
		t.Fatal("lost unconfirmed stop")
	}
}

func TestWorkerLongTurnResumeAndReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := testWorkerRequest()
		calls, writes := 0, 0
		var saved []contract.WorkerCheckpoint
		req.Worker.Checkpoint = func(p contract.WorkerCheckpoint, final bool) *TurnError {
			if final {
				saved = append(saved, p)
			}
			return nil
		}
		rt := workerFixture{run: func(ctx context.Context, r TurnRequest, sink EventSink) TurnResult {
			calls++
			if e := r.BeforePrompt("thread-1"); e != nil {
				t.Fatal(e)
			}
			emit := func(event TurnEvent) {
				if err := sink.Emit(ctx, event); err != nil {
					t.Fatal(err)
				}
			}
			if calls == 1 {
				for i := range 100 {
					tool := contract.ToolActivity{ID: fmt.Sprint(i), Kind: "exec_command"}
					emit(TurnEvent{Kind: TurnEventToolCallStart, Tool: &tool})
					emit(TurnEvent{Kind: TurnEventToolCallStart, Tool: &tool})
					tool.Status = "completed"
					emit(TurnEvent{Kind: TurnEventToolCallUpdate, Tool: &tool})
				}
				writes++
				emit(TurnEvent{Kind: TurnEventTextDelta, Text: "report saved"})
				emit(TurnEvent{Kind: TurnEventActivityUpdate, Activity: &contract.ActivityUpdate{Kind: modelusage.Kind, Payload: modelusage.Usage{Known: true, Input: 9_000_000, Cached: 8_000_000, Output: 10, Total: 9_000_010}}})
				time.Sleep(35 * time.Minute)
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				return workerExit()
			}
			if len(saved) != 1 || saved[0].Completed != 100 || saved[0].Pending != 0 || saved[0].Tokens != 9_000_010 || saved[0].Tools != 100 {
				t.Fatalf("checkpoint before retry: %+v", saved)
			}
			if r.Continuation != contract.ContinuationRequireExisting || r.ID != req.ID || r.ConversationKey != req.ConversationKey || len(r.Input) != 1 || strings.Contains(r.Input[0].Text, "ORIGINAL_WORKER_INSTRUCTION") || !strings.Contains(r.Input[0].Text, "report saved") {
				t.Fatalf("incorrect continuation: %+v", r)
			}
			emit(TurnEvent{Kind: TurnEventActivityUpdate, Activity: &contract.ActivityUpdate{Kind: modelusage.Kind, Payload: modelusage.Usage{Known: true, Input: 2, Output: 1, Total: 3}}})
			return TurnResult{Status: TurnSucceeded, Output: "done", Dispatched: true}
		}}
		engine := New(nil)
		engine.runtimes = directConversationResolver{runtime: rt}
		var usage *modelusage.Usage
		sink := EventSinkFunc(func(_ context.Context, event TurnEvent) error {
			if event.Activity != nil {
				usage = modelusage.Decode(event.Activity.Payload)
			}
			return nil
		})
		for range 2 {
			res := engine.Conversations("agent-a").Run(t.Context(), req, sink)
			if res.Status != TurnSucceeded || res.Output != "done" || writes != 1 || calls != 2 || len(saved) != 2 || saved[1].Tokens != 9_000_013 || usage == nil || usage.Cached != 8_000_000 || usage.Output != 11 {
				t.Fatalf("result=%+v calls=%d saved=%+v usage=%+v", res, calls, saved, usage)
			}
		}
		req.Worker = testWorkerRequest().Worker
		req.Worker.Attempt++
		if r := engine.Conversations("agent-a").Run(t.Context(), req, nil); r.Error == nil || r.Error.Code != ErrorInvalidRequest {
			t.Fatal("different attempt replayed cached result")
		}
	})
}

func TestWorkerRecoveryBoundaries(t *testing.T) {
	for _, scenario := range []string{"shutdown", "pause", "submitted", "pending-tool", "unconfirmed-stream", "interaction", "persist-failed", "session-changed", "repeated-crash", "direct", "user-interrupt", "unexpected-interrupt"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				req := testWorkerRequest()
				if scenario == "direct" {
					req.Worker = nil
				}
				var paused atomic.Bool
				if req.Worker != nil {
					req.Worker.CanResume = func() bool { return !paused.Load() }
				}
				if scenario == "persist-failed" {
					req.Worker.Checkpoint = func(contract.WorkerCheckpoint, bool) *TurnError {
						return &TurnError{Code: ErrorRuntimeFailed, Message: "disk unavailable"}
					}
				}
				calls := 0
				rt := workerFixture{run: func(ctx context.Context, r TurnRequest, sink EventSink) TurnResult {
					if r.BeforePrompt != nil {
						thread := "original"
						if scenario == "session-changed" && calls > 0 {
							thread = "replacement"
						}
						if err := r.BeforePrompt(thread); err != nil {
							return TurnResult{Status: TurnFailed, Error: err}
						}
					}
					calls++
					switch scenario {
					case "pause":
						time.AfterFunc(time.Millisecond, func() { paused.Store(true) })
					case "shutdown":
						time.AfterFunc(time.Millisecond, cancel)
					case "submitted":
						paused.Store(true)
					case "unconfirmed-stream":
						interrupted := workerExit()
						interrupted.WorkerRecoveryRequired = true
						return interrupted
					case "pending-tool":
						_ = sink.Emit(ctx, TurnEvent{Kind: TurnEventToolCallStart, Tool: &contract.ToolActivity{ID: "write"}})
					case "interaction":
						_ = sink.Emit(ctx, TurnEvent{Kind: TurnEventInteractionRequest, Interaction: &contract.InteractionRequest{ID: "ask"}})
					case "user-interrupt", "unexpected-interrupt":
						return TurnResult{Status: TurnFailed, Dispatched: true, Error: &TurnError{Code: contract.ErrorRuntimeInterrupted, UnexpectedInterrupt: scenario == "unexpected-interrupt"}}
					}
					return workerExit()
				}}
				result := runTurn(ctx, rt, req, nil)
				want := 1
				if scenario == "repeated-crash" || scenario == "unexpected-interrupt" {
					want = 3
				}
				if calls != want || !result.Dispatched || result.Error == nil {
					t.Fatalf("calls=%d result=%+v", calls, result)
				}
				uncertain := scenario == "pending-tool" || scenario == "unconfirmed-stream" || scenario == "persist-failed"
				if result.WorkerRecoveryRequired != uncertain {
					t.Fatalf("recovery flag=%v, want %v", result.WorkerRecoveryRequired, uncertain)
				}
				if scenario == "session-changed" && result.Error.Code != ErrorConversationNotResumable {
					t.Fatal(result)
				}
				if scenario == "shutdown" && result.Status != TurnCanceled {
					t.Fatal(result)
				}
			})
		})
	}
}

func TestWorkerRetryRequiresFreshTransientModelFailure(t *testing.T) {
	failed := failedResult(ErrorRuntimeFailed, "failed")
	status := diagnostics.ModelRequestStatus{State: "failed", At: time.Now(), HTTPStatus: 503}
	for _, code := range []int{400, 401, 403, 413, 429, 500, 502, 503, 504} {
		status.HTTPStatus = code
		if retryWorkerFailure(failed, diagnostics.ModelRequestStatus{}, status) != (code >= 500) || retryWorkerFailure(failed, status, status) {
			t.Fatalf("wrong recovery decision for %d", code)
		}
	}
	status.HTTPStatus = 0
	status.Category = "connection"
	if !retryWorkerFailure(failed, diagnostics.ModelRequestStatus{}, status) {
		t.Fatal("connection failure ignored")
	}
}

func TestWorkerLoopNoticeIsAdvisory(t *testing.T) {
	w := workerRun{calls: map[string]workerCall{}, stalled: make(chan struct{}, 2)}
	for i := range 6 {
		w.observe(&TurnEvent{Kind: TurnEventToolCallUpdate, Tool: &contract.ToolActivity{Kind: "read", ID: fmt.Sprint(i), InputSummary: "missing", Status: "failed", OutputSummary: "missing file"}})
	}
	if len(w.stalled) != 1 || w.progress.Tools != 6 || w.progress.Pending != 0 {
		t.Fatal("expected a single warning and uninterrupted progress")
	}
}

func TestWorkerSuccessRequiresConfirmedToolEffects(t *testing.T) {
	for _, status := range []string{"canceled", "interrupted", "missing", "completed"} {
		t.Run(status, func(t *testing.T) {
			runtime := workerFixture{run: func(ctx context.Context, r TurnRequest, sink EventSink) TurnResult {
				tool := contract.ToolActivity{ID: "write", Kind: "exec_command"}
				if err := sink.Emit(ctx, TurnEvent{Kind: TurnEventToolCallStart, Tool: &tool}); err != nil {
					t.Fatal(err)
				}
				if status != "missing" {
					tool.Status = status
					if err := sink.Emit(ctx, TurnEvent{Kind: TurnEventToolCallUpdate, Tool: &tool}); err != nil {
						t.Fatal(err)
					}
				}
				return TurnResult{Status: TurnSucceeded, Dispatched: true, Output: "done"}
			}}
			result := runTurn(t.Context(), runtime, testWorkerRequest(), nil)
			if result.Status != TurnSucceeded || result.WorkerRecoveryRequired != (status != "completed") {
				t.Fatalf("status=%s recovery=%v", result.Status, result.WorkerRecoveryRequired)
			}
		})
	}
}
