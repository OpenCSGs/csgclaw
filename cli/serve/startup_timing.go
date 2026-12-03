package serve

import (
	"log/slog"
	"sync"
	"time"
)

// Startup phases that block the listener longer than this are reported while
// they are still running, so a launch that never finishes still names its
// blocking step, and again with their duration when they finish.
const startupPhaseSlowThreshold = 2 * time.Second

// startupTimer records how long each blocking server startup phase takes.
// begin closes the previous phase. A nil timer is valid and records nothing.
type startupTimer struct {
	mu        sync.Mutex
	now       func() time.Time
	afterFunc func(time.Duration, func()) func() bool
	started   time.Time
	phase     string
	phaseFrom time.Time
	stopWatch func() bool
	phases    []any
}

func newStartupTimer() *startupTimer {
	return newStartupTimerWithClock(time.Now, func(d time.Duration, f func()) func() bool {
		return time.AfterFunc(d, f).Stop
	})
}

func newStartupTimerWithClock(now func() time.Time, afterFunc func(time.Duration, func()) func() bool) *startupTimer {
	return &startupTimer{now: now, afterFunc: afterFunc, started: now()}
}

func (t *startupTimer) begin(phase string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endLocked()
	t.phase = phase
	t.phaseFrom = t.now()
	slog.Debug("server startup phase started", "phase", phase)
	t.stopWatch = t.afterFunc(startupPhaseSlowThreshold, func() {
		slog.Warn("server startup phase still running", "phase", phase, "elapsed", startupPhaseSlowThreshold)
	})
}

func (t *startupTimer) endLocked() {
	if t.phase == "" {
		return
	}
	t.stopWatch()
	duration := t.now().Sub(t.phaseFrom).Round(time.Millisecond)
	t.phases = append(t.phases, slog.Duration(t.phase, duration))
	if duration >= startupPhaseSlowThreshold {
		slog.Warn("server startup phase slow", "phase", t.phase, "duration", duration)
	}
	t.phase = ""
}

// finish closes the current phase and logs the startup summary.
func (t *startupTimer) finish() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endLocked()
	slog.Info("server startup timing",
		"total", t.now().Sub(t.started).Round(time.Millisecond),
		slog.Group("phases", t.phases...),
	)
}

// stop cancels a pending watchdog when startup exits early. It is idempotent.
func (t *startupTimer) stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.phase != "" {
		t.stopWatch()
		t.phase = ""
	}
}
