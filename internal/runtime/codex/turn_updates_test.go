package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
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

func TestTurnUpdatesSteerDefersNoticeThenFlushesFollowUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		const notice = "Two unread messages. Read the current conversation."
		const guidance = "Change course; fix the failing test first."
		acknowledged := make(chan error, 2)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(after uint64) (uint64, string) {
				if after >= 2 {
					return after, ""
				}
				return 2, notice
			},
			LatestSteer: func(after uint64) (uint64, string) {
				if after >= 7 {
					return after, ""
				}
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

		first := f.receive(t, "turn/steer")
		var firstParams struct {
			ExpectedTurnID      string `json:"expectedTurnId"`
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(first.Params, &firstParams); err != nil {
			t.Fatal(err)
		}
		if firstParams.ExpectedTurnID != "turn" || firstParams.ClientUserMessageID != "csgclaw-steer-7" ||
			len(firstParams.Input) != 1 || firstParams.Input[0].Text != guidance {
			t.Fatalf("wrong steer payload: %s", first.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: first.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		// The notice was displaced by the steer. Nothing else will signal the
		// one-slot Ready buffer, so the follow-up has to be armed by the flush.
		time.Sleep(turnUpdateBatchDelay)
		second := f.receive(t, "turn/steer")
		var secondParams struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(second.Params, &secondParams); err != nil {
			t.Fatal(err)
		}
		if secondParams.ClientUserMessageID != "" ||
			len(secondParams.Input) != 1 || secondParams.Input[0].Text != notice {
			t.Fatalf("deferred notice was not flushed alone: %s", second.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: second.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		select {
		case err := <-acknowledged:
			if err != nil {
				t.Fatalf("steer request rejected: %v", err)
			}
		default:
			t.Fatal("steer request was not acknowledged")
		}
		// Exactly one follow-up: if the flush re-armed itself again, the extra
		// probe would show up here instead of leaving the turn waiting.
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

// Fairness bound: a notice may lose one round to guidance, never more. A stream
// of steers faster than the batch delay must not starve it, so the second round
// goes to the notice and the steer that was held back follows.
func TestTurnUpdatesNoticeLosesAtMostOneRoundToConsecutiveSteers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		const notice = "Two unread messages. Read the current conversation."
		const firstGuidance = "First course change."
		const secondGuidance = "Second course change."
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(after uint64) (uint64, string) {
				if after >= 2 {
					return after, ""
				}
				return 2, notice
			},
			LatestSteer: func(after uint64) (uint64, string) {
				switch {
				case after < 7:
					return 7, firstGuidance
				case after < 9:
					return 9, secondGuidance
				default:
					return after, ""
				}
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)

		first := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{ID: first.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		// Second round: the pending steer would displace the notice a second
		// time, so the notice gets this round instead.
		time.Sleep(turnUpdateBatchDelay)
		second := f.receive(t, "turn/steer")
		var secondParams struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(second.Params, &secondParams); err != nil {
			t.Fatal(err)
		}
		if secondParams.ClientUserMessageID != "" ||
			len(secondParams.Input) != 1 || secondParams.Input[0].Text != notice {
			t.Fatalf("notice did not get its round back: %s", second.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: second.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		time.Sleep(turnUpdateBatchDelay)
		third := f.receive(t, "turn/steer")
		var thirdParams struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(third.Params, &thirdParams); err != nil {
			t.Fatal(err)
		}
		if thirdParams.ClientUserMessageID != "csgclaw-steer-9" ||
			len(thirdParams.Input) != 1 || thirdParams.Input[0].Text != secondGuidance {
			t.Fatalf("withheld steer was dropped: %s", third.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: third.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

// A steer that times out may leave the turn running, so the notice it displaced
// must still be flushed even though the steer failed.
func TestTurnUpdatesFlushesDisplacedNoticeAfterSteerTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		const notice = "Two unread messages. Read the current conversation."
		failed := make(chan error, 1)
		// The steer queue acknowledges entries on failure and drops them, so the
		// retry has to see an empty steer, exactly like ingress.steerQueue.ack.
		steerRetracted := false
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(after uint64) (uint64, string) {
				if after >= 2 {
					return after, ""
				}
				return 2, notice
			},
			LatestSteer: func(after uint64) (uint64, string) {
				if steerRetracted || after >= 7 {
					return after, ""
				}
				return 7, "Change course; fix the failing test first."
			},
			SteerDone: func(_ uint64, err error) {
				steerRetracted = true
				failed <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)

		// Never answer the steer request; the runtime deadline has to expire.
		f.receive(t, "turn/steer")
		time.Sleep(turnUpdateTimeout + turnUpdateBatchDelay)
		synctest.Wait()
		select {
		case err := <-failed:
			if !errors.Is(err, contract.ErrSteerUncertain) {
				t.Fatalf("timeout reported as %v, want ErrSteerUncertain", err)
			}
		default:
			t.Fatal("steer timeout was not reported")
		}

		second := f.receive(t, "turn/steer")
		var params struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(second.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.ClientUserMessageID != "" ||
			len(params.Input) != 1 || params.Input[0].Text != notice {
			t.Fatalf("notice displaced by a timed-out steer was stranded: %s", second.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: second.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

// A compaction rejection means the turn is still alive and only guidance is
// refused, so the notice displaced by this round must still be flushed.
func TestTurnUpdatesFlushesDisplacedNoticeAfterCompactionRejection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		const notice = "Two unread messages. Read the current conversation."
		rejected := make(chan error, 1)
		steerRetracted := false
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(after uint64) (uint64, string) {
				if after >= 2 {
					return after, ""
				}
				return 2, notice
			},
			LatestSteer: func(after uint64) (uint64, string) {
				if steerRetracted || after >= 7 {
					return after, ""
				}
				return 7, "Change course."
			},
			SteerDone: func(_ uint64, err error) {
				steerRetracted = true
				rejected <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)

		request := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{
			ID:    request.ID,
			Error: json.RawMessage(`{"code":-32603,"message":"ActiveTurnNotSteerable { turn_kind: Compact }"}`),
		})
		synctest.Wait()
		select {
		case err := <-rejected:
			if !errors.Is(err, contract.ErrTurnNotSteerable) {
				t.Fatalf("compaction rejection reported as %v, want ErrTurnNotSteerable", err)
			}
		default:
			t.Fatal("compaction rejection was not reported")
		}

		time.Sleep(turnUpdateBatchDelay)
		second := f.receive(t, "turn/steer")
		var params struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(second.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.ClientUserMessageID != "" ||
			len(params.Input) != 1 || params.Input[0].Text != notice {
			t.Fatalf("notice displaced by a compaction rejection was stranded: %s", second.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: second.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

// A notice-only round that fails must not park the steer it displaced: the next
// round belongs to the steer rather than a retry of the failed notice.
func TestTurnUpdatesRetriesWithheldSteerAfterNoticeFlushFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		// The first steer is accepted and answered; a second one is already
		// waiting when the notice takes its turn.
		pendingSteer := uint64(7)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(uint64) (uint64, string) {
				return 2, "Two unread messages."
			},
			LatestSteer: func(after uint64) (uint64, string) {
				if after >= pendingSteer {
					return after, ""
				}
				return pendingSteer, "Change course."
			},
			SteerDone: func(_ uint64, err error) {
				if err == nil {
					pendingSteer = 9
				}
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)

		first := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{ID: first.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		time.Sleep(turnUpdateBatchDelay)
		noticeRound := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{
			ID:    noticeRound.ID,
			Error: json.RawMessage(`{"code":-32600,"message":"turn is not ready"}`),
		})
		synctest.Wait()

		time.Sleep(turnUpdateBatchDelay)
		third := f.receive(t, "turn/steer")
		var params struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(third.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.ClientUserMessageID != "csgclaw-steer-9" ||
			len(params.Input) != 1 || params.Input[0].Text != "Change course." {
			t.Fatalf("withheld steer did not get the round after the failed notice: %s", third.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: third.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		// The notice that lost the round is still pending, so it follows.
		time.Sleep(turnUpdateBatchDelay)
		fourth := f.receive(t, "turn/steer")
		var noticeParams struct {
			ClientUserMessageID string `json:"clientUserMessageId"`
			Input               []struct{ Type, Text string }
		}
		if err := json.Unmarshal(fourth.Params, &noticeParams); err != nil {
			t.Fatal(err)
		}
		if noticeParams.ClientUserMessageID != "" || len(noticeParams.Input) != 1 || noticeParams.Input[0].Text != "Two unread messages." {
			t.Fatalf("notice was dropped after the steer took its round: %s", fourth.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: fourth.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()
		time.Sleep(turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

// A notice-only round still names expectedTurnId, so "no active turn" proves the
// turn ended and must stop re-arming instead of retrying a dead turn.
func TestTurnUpdatesStopsWhenNoticeRoundReportsTheTurnIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		pendingSteer := uint64(7)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(uint64) (uint64, string) {
				return 2, "Two unread messages."
			},
			LatestSteer: func(after uint64) (uint64, string) {
				if after >= pendingSteer {
					return after, ""
				}
				return pendingSteer, "Change course."
			},
			SteerDone: func(_ uint64, err error) {
				if err == nil {
					pendingSteer = 9
				}
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)

		first := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{ID: first.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()

		time.Sleep(turnUpdateBatchDelay)
		noticeRound := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{
			ID:    noticeRound.ID,
			Error: json.RawMessage(`{"code":-32600,"message":"no active turn"}`),
		})
		synctest.Wait()
		time.Sleep(2 * turnUpdateBatchDelay)
		f.requireWaiting(t)
	})
}

func TestTurnUpdatesRejectedSteerDoesNotRescheduleNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		rejected := make(chan error, 1)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			Latest: func(uint64) (uint64, string) {
				return 2, "Two unread messages."
			},
			LatestSteer: func(uint64) (uint64, string) {
				return 7, "Change course."
			},
			SteerDone: func(_ uint64, err error) {
				rejected <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)

		request := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{
			ID:    request.ID,
			Error: json.RawMessage(`{"code":-32600,"message":"no active turn to steer"}`),
		})
		synctest.Wait()
		select {
		case err := <-rejected:
			if !errors.Is(err, contract.ErrNoActiveTurn) {
				t.Fatalf("rejection = %v, want ErrNoActiveTurn", err)
			}
		default:
			t.Fatal("rejected steer was not reported")
		}

		// A rejected steer must not re-arm the notice flush.
		time.Sleep(2 * turnUpdateBatchDelay)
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
			// The pipe deadline and the context deadline carry the same instant, and
			// the pipe can win: the frame may be half-written, so it is uncertain.
			name: "pipe deadline fired before the context",
			err:  os.ErrDeadlineExceeded,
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

// A probe frame is capped at one pipe write (512 bytes). Guidance is written by
// the user and the API accepts up to 64 KiB of it, so it must not be subject
// to that cap.
func TestTurnUpdatesSendsGuidanceLongerThanAProbeFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 1)
		guidance := strings.Repeat("先停下手里的改动，", 60)
		if len(guidance) <= 512 {
			t.Fatalf("fixture: guidance must exceed one probe frame, got %d bytes", len(guidance))
		}
		acknowledged := make(chan error, 1)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			LatestSteer: func(uint64) (uint64, string) {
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
			Input []struct{ Type, Text string }
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if len(params.Input) != 1 || params.Input[0].Text != guidance {
			t.Fatalf("guidance was truncated or dropped: %s", request.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: request.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		synctest.Wait()
		select {
		case err := <-acknowledged:
			if err != nil {
				t.Fatalf("long guidance rejected: %v", err)
			}
		default:
			t.Fatal("accepted guidance was not acknowledged")
		}
	})
}

// Once the app-server reports that turn/steer does not exist, later guidance
// on the same turn is answered as unsupported right away instead of leaving
// its caller to wait out the receipt timeout.
func TestTurnUpdatesAnswersLaterSteersUnsupportedAfterMethodNotFound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signal := make(chan struct{}, 2)
		pendingSteer := uint64(7)
		acknowledged := make(chan error, 2)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{
			Ready: signal,
			LatestSteer: func(after uint64) (uint64, string) {
				if after >= pendingSteer {
					return after, ""
				}
				return pendingSteer, "Change course."
			},
			SteerDone: func(through uint64, err error) {
				acknowledged <- err
			},
		})
		f := startQuietTurnWithContext(t, ctx)
		defer close(f.live.done)

		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		first := f.receive(t, "turn/steer")
		f.live.appClient.handleMessage(appServerWireMessage{
			ID:    first.ID,
			Error: json.RawMessage(`{"code":-32601,"message":"method not found: turn/steer"}`),
		})
		synctest.Wait()
		if err := <-acknowledged; !errors.Is(err, contract.ErrSteerUnsupported) {
			t.Fatalf("first steer error = %v, want ErrSteerUnsupported", err)
		}

		pendingSteer = 8
		signal <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		synctest.Wait()
		if err := <-acknowledged; !errors.Is(err, contract.ErrSteerUnsupported) {
			t.Fatalf("second steer error = %v, want ErrSteerUnsupported", err)
		}
		if len(f.requests) != 0 {
			t.Fatalf("a steer was sent after the app-server said turn/steer is missing: %+v", <-f.requests)
		}
	})
}

func TestTurnUpdatesNudgesStalledWorkerWithoutUserSteer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stalled := make(chan struct{}, 1)
		ctx := contract.WithTurnInputUpdates(context.Background(), contract.TurnInputUpdates{WorkerStalled: stalled})
		f := startQuietTurnWithContext(t, ctx)
		defer func() { close(f.live.done); <-f.done }()
		stalled <- struct{}{}
		time.Sleep(turnUpdateBatchDelay)
		req := f.receive(t, "turn/steer")
		if !strings.Contains(string(req.Params), "change strategy") || strings.Contains(string(req.Params), "clientUserMessageId") {
			t.Fatalf("bad nudge: %s", req.Params)
		}
		f.live.appClient.handleMessage(appServerWireMessage{ID: req.ID, Result: json.RawMessage(`{"turnId":"turn"}`)})
		f.requireWaiting(t)
	})
}
