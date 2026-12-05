// Regression guards for the "settings save spins forever" bug class.
//
// The gate is exclusive by design, so a stuck holder must never be force-released
// (that would run a second mutation concurrently with the stuck body). The safe
// contract is:
//
//  1. a waiter returns ErrMutationBusy in bounded time instead of blocking
//     forever when the holder never releases, and
//  2. a holder that exceeds HoldWarnAfter is reported with goroutine stacks, so
//     the stuck body is identifiable from logs alone.
//
// Both are asserted here; removing either mechanism turns these tests red.
package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMutationWaitIsBoundedInsteadOfHanging(t *testing.T) {
	c := &Coordinator{MutationWaitTimeout: 200 * time.Millisecond}

	if _, release, err := c.MutationPrepare(context.Background(), "agent-x", nil); err != nil {
		t.Fatalf("holder acquire: %v", err)
	} else {
		_ = release // deliberately not released: simulates a body that never returns
	}

	// Background, not a deadline: the coordinator itself must bound the wait.
	done := make(chan error, 1)
	go func() {
		_, releaseB, err := c.MutationPrepare(context.Background(), "agent-x", nil)
		if err == nil {
			releaseB()
		}
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, ErrMutationBusy) {
			t.Fatalf("waiter returned %v, want ErrMutationBusy", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiter hung behind a stuck holder: no bound on the gate wait")
	}
}

func TestHeldGateIsReportedWithStacks(t *testing.T) {
	type report struct {
		agentID string
		kind    string
		held    time.Duration
		stack   []byte
	}
	reports := make(chan report, 1)
	c := &Coordinator{
		HoldWarnAfter: 50 * time.Millisecond,
		reportHold: func(agentID, kind string, held time.Duration, stack []byte) {
			reports <- report{agentID: agentID, kind: kind, held: held, stack: stack}
		},
	}

	_, release, err := c.MutationPrepare(context.Background(), "agent-y", nil)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer release()

	select {
	case got := <-reports:
		if got.agentID != "agent-y" || got.kind != "mutation" {
			t.Fatalf("report = %q/%q, want agent-y/mutation", got.agentID, got.kind)
		}
		if len(got.stack) == 0 {
			t.Fatal("report carried no goroutine stack")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a gate held past HoldWarnAfter was never reported")
	}
}
