package agents

import (
	"context"
	"errors"
	"testing"
	"time"

	"csgclaw/internal/agentengine/lifecycle"
	"csgclaw/internal/config"
)

// A save queued behind a mutation that never returns must surface
// ErrMutationBusy to the caller instead of blocking until the process restarts.
// The API layer maps that error to 409, so this is the contract that keeps the
// settings page from spinning forever.
func TestUpdateRecordReportsBusyWhenGateIsHeld(t *testing.T) {
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", "")
	if err != nil {
		t.Fatalf("NewController() error = %v", err)
	}

	coord := svc.LifecycleCoordinator()
	coord.MutationWaitTimeout = 100 * time.Millisecond

	id := canonicalAgentID("u-dev")
	if _, release, err := coord.Mutation(context.Background(), id); err != nil {
		t.Fatalf("hold gate: %v", err)
	} else {
		defer release() // held for the whole test: simulates a stuck body
	}

	_, err = svc.UpdateRecord(context.Background(), "u-dev", UpdateRequest{})
	if !errors.Is(err, lifecycle.ErrMutationBusy) {
		t.Fatalf("UpdateRecord() error = %v, want ErrMutationBusy", err)
	}
}