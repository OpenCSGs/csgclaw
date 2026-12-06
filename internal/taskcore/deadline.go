package taskcore

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Task deadlines use two clocks, the way job schedulers separate queue time
// from run time (Temporal's ScheduleToStart/StartToClose, Kubernetes'
// activeDeadlineSeconds alongside liveness probes):
//
//   - An explicit TimeoutAt is an absolute promise and is honoured as written.
//   - A task with no deadline gets an idle window that resets whenever the task
//     reports progress. A long turn that is still producing updates is never cut
//     off mid-thought, and a stalled task still cannot spin forever.
//
// The policy lives here, not in one caller, because room tasks and team tasks
// share the same aggregate; a rule that only covers half of them leaves the
// other half spinning forever.
const (
	TaskQueueTimeoutEnv = "CSGCLAW_TASK_QUEUE_TIMEOUT_MINUTES"
	TaskIdleTimeoutEnv  = "CSGCLAW_TASK_IDLE_TIMEOUT_MINUTES"

	DefaultTaskQueueTimeout = 30 * time.Minute
	DefaultTaskIdleTimeout  = 90 * time.Minute

	// TaskIdleHistoryWindow keeps an upgrade from failing a backlog in one read.
	// A task untouched for a week is history, not running work.
	TaskIdleHistoryWindow = 7 * 24 * time.Hour
)

// TaskQueueTimeout is how long a task may wait unclaimed before it is failed.
func TaskQueueTimeout() time.Duration {
	return envMinutes(TaskQueueTimeoutEnv, DefaultTaskQueueTimeout)
}

// TaskIdleTimeout is how long a claimed task may go without progress.
func TaskIdleTimeout() time.Duration {
	return envMinutes(TaskIdleTimeoutEnv, DefaultTaskIdleTimeout)
}

func envMinutes(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return time.Duration(n) * time.Minute
		}
	}
	return fallback
}

// CanExpire reports whether a task in this status is still live work that a
// deadline may end. Terminal states and the deliberate stop handshake are not.
func CanExpire(status string) bool {
	switch status {
	case StatusPending, StatusAssigned, StatusInProgress, StatusBlocked:
		return true
	default:
		return false
	}
}

// DeadlineReason reports whether a task is overdue and the message that explains
// it. Callers set the task to failed with that message.
func DeadlineReason(status string, timeoutAt *time.Time, updatedAt, now time.Time) (string, bool) {
	if !CanExpire(status) {
		return "", false
	}
	if timeoutAt != nil {
		if now.Before(*timeoutAt) {
			return "", false
		}
		return fmt.Sprintf("task timed out at %s with no result", timeoutAt.UTC().Format(time.RFC3339)), true
	}
	window := TaskIdleTimeout()
	if status == StatusPending || status == StatusAssigned || status == StatusQueued {
		window = TaskQueueTimeout()
	}
	idle := now.Sub(updatedAt)
	if idle > TaskIdleHistoryWindow {
		return "", false
	}
	if idle < window {
		return "", false
	}
	return fmt.Sprintf("task idle for %s with no result (limit %s)", idle.Round(time.Second), window), true
}
