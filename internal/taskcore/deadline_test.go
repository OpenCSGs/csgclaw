package taskcore

import (
	"strings"
	"testing"
	"time"
)

func TestDeadlineReasonHonoursExplicitTimeout(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	reason, overdue := DeadlineReason(StatusInProgress, &past, time.Now(), time.Now())
	if !overdue || !strings.Contains(reason, "timed out at") {
		t.Fatalf("reason = %q, overdue = %t", reason, overdue)
	}
}

func TestDeadlineReasonSeparatesQueueFromRun(t *testing.T) {
	now := time.Now()
	queued := now.Add(-45 * time.Minute)
	if reason, overdue := DeadlineReason(StatusAssigned, nil, queued, now); !overdue || !strings.Contains(reason, "limit 30m") {
		t.Fatalf("queued task: reason = %q, overdue = %t", reason, overdue)
	}
	if _, overdue := DeadlineReason(StatusInProgress, nil, queued, now); overdue {
		t.Fatal("a running task was judged by the queue window")
	}
}

func TestDeadlineReasonLeavesHistoryAlone(t *testing.T) {
	now := time.Now()
	if _, overdue := DeadlineReason(StatusInProgress, nil, now.Add(-8*24*time.Hour), now); overdue {
		t.Fatal("historical task was failed by the idle rule")
	}
}

func TestDeadlineReasonLeavesTerminalStatesAlone(t *testing.T) {
	now := time.Now()
	old := now.Add(-24 * time.Hour)
	for _, status := range []string{StatusCompleted, StatusFailed, StatusCancelled, StatusReview, StatusStopping} {
		if CanExpire(status) {
			t.Fatalf("%s must not be expirable", status)
		}
		if _, overdue := DeadlineReason(status, nil, old, now); overdue {
			t.Fatalf("%s was judged overdue", status)
		}
	}
}
