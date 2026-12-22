//go:build !windows

package processgroup

import (
	"errors"
	"syscall"
	"testing"
	"time"
)

func TestForcedStopWaitsForReapingAfterPermissionError(t *testing.T) {
	checks := 0
	check := func(int) (bool, error) {
		checks++
		return checks == 1, nil
	}
	if err := waitForExit(42, syscall.EPERM, time.Now().Add(time.Second), check); err != nil || checks != 2 {
		t.Fatalf("expected confirmed exit after two checks, got %v (%d checks)", err, checks)
	}
}

func TestForcedStopPreservesPermissionErrorForLiveGroup(t *testing.T) {
	check := func(int) (bool, error) { return true, nil }
	if err := waitForExit(42, syscall.EPERM, time.Now(), check); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("live process group: %v", err)
	}
}
