package codex

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/modelcap"
)

func TestTurnUpdatesCarriesUserSteerAndConfirmsTheExactTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		const guidance = "Stop editing the old file; fix the failing test first."
		acknowledged := make(chan error, 1)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			LatestSteer: func(after uint64) (uint64, string) {
				return 7, guidance
			},
			SteerDone: func(_ uint64, err error) {
				acknowledged <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		request := f.receive(t, "turn/steer")
		var params struct {
			ExpectedTurnID      string `json:"expectedTurnId"`
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.ExpectedTurnID != "turn" || params.ClientUserMessageID != "csgclaw-steer-7" ||
			len(params.Input) != 1 || params.Input[0].Text != guidance {
			t.Fatalf("wrong steer payload: %s", request.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: request.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()
		select {
		case err := <-acknowledged:
			if err != nil {
				t.Fatalf("steer rejected: %v", err)
			}
		default:
			t.Fatal("accepted steer was not acknowledged")
		}
	})
}

func TestTurnUpdatesRejectsASteerAcceptedByAnotherTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		acknowledged := make(chan error, 1)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			LatestSteer: func(uint64) (uint64, string) {
				return 3, "change direction"
			},
			SteerDone: func(_ uint64, err error) {
				acknowledged <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		request := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{ID: request.ID, Result: json.RawMessage(`{"turnId":"another-turn"}`)})
		synctest.Wait()
		select {
		case err := <-acknowledged:
			if err == nil {
				t.Fatal("steer accepted by a different turn was treated as success")
			}
		default:
			t.Fatal("mismatched steer was not reported")
		}
	})
}

func TestTurnUpdatesAcceptsASteerWithoutATurnID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		acknowledged := make(chan error, 1)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			LatestSteer: func(uint64) (uint64, string) {
				return 3, "change direction"
			},
			SteerDone: func(_ uint64, err error) {
				acknowledged <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		request := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{ID: request.ID, Result: json.RawMessage(`{}`)})
		synctest.Wait()
		select {
		case err := <-acknowledged:
			if err != nil {
				t.Fatalf("steer without a turn id was rejected: %v", err)
			}
		default:
			t.Fatal("steer without a turn id was not acknowledged")
		}
	})
}

func TestTurnUpdatesSteerCurrentTurnAfterCompaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 2)
		const notice = "Two unread messages. Read the current conversation."
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(after uint64) (uint64, string) {
				if after == 2 {
					return after, ""
				}
				return 2, notice
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		f.live.mu.Lock()
		f.live.contextUsage = map[string]modelcap.ContextUsage{"thread": {Compacting: true}}
		f.live.mu.Unlock()
		signal <- struct{}{}
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
		f.live.mu.Lock()
		delete(f.live.contextUsage, "thread")
		f.live.mu.Unlock()
		f.live.notifyAppServerTurn("thread", appServerTurnResult{turnID: "turn", progress: true, activity: "item/completed"})
		time.Sleep(turnUpdateBatchDelay)
		request := f.receive(t, "turn/steer")
		var params struct {
			ExpectedTurnID string `json:"expectedTurnId"`
			Input          []struct{ Type, Text string }
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.ExpectedTurnID != "turn" || len(params.Input) != 1 || params.Input[0].Type != "text" || params.Input[0].Text != notice {
			t.Fatalf("wrong steer payload: %s", request.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: request.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

func TestClassifySteerErrorSeparatesLifecycleRejections(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{
			name: "finished turn",
			err:  appServerRPCError{Code: appServerRPCInvalidRequest, Message: "no active turn to steer"},
			want: contract.ErrNoActiveTurn,
		},
		{
			name: "stale expected turn",
			err:  appServerRPCError{Code: appServerRPCInvalidRequest, Message: "expected active turn id turn-1 but found turn-2"},
			want: contract.ErrNoActiveTurn,
		},
		{
			name: "compaction turn",
			err:  appServerRPCError{Code: appServerRPCInternalError, Message: "ActiveTurnNotSteerable { turn_kind: Compact }"},
			want: contract.ErrTurnNotSteerable,
		},
		{
			name: "runtime without turn steer",
			err:  appServerRPCError{Code: appServerRPCMethodNotFound, Message: "method not found: turn/steer"},
			want: contract.ErrSteerUnsupported,
		},
		{
			name: "timed out after delivery",
			err:  context.DeadlineExceeded,
			want: contract.ErrSteerUncertain,
		},
		{
			name: "ordinary rejection",
			err:  appServerRPCError{Code: appServerRPCInternalError, Message: "turn is not ready"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifySteerError(tc.err)
			if tc.want == nil {
				if errors.Is(got, contract.ErrNoActiveTurn) || errors.Is(got, contract.ErrTurnNotSteerable) || errors.Is(got, contract.ErrSteerUnsupported) {
					t.Fatalf("ordinary error was classified as lifecycle rejection: %v", got)
				}
				return
			}
			if !errors.Is(got, tc.want) {
				t.Fatalf("classified error=%v, want %v", got, tc.want)
			}
		})
	}
}
