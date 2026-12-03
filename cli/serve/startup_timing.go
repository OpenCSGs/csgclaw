package serve

import (
	"log/slog"
	"time"
)

// Startup phases that block the listener longer than this are reported as they
// finish, so a stalled launch identifies its blocking step.
const startupPhaseSlowThreshold = 2 * time.Second

// startupTimer records how long each blocking server startup phase takes.
// A nil timer is valid and records nothing.
type startupTimer struct {
	now     func() time.Time
	started time.Time
	last    time.Time
	phases  []any
}

func newStartupTimer() *startupTimer {
	return newStartupTimerWithClock(time.Now)
}

func newStartupTimerWithClock(now func() time.Time) *startupTimer {
	started := now()
	return &startupTimer{now: now, started: started, last: started}
}

func (t *startupTimer) mark(phase string) {
	if t == nil {
		return
	}
	now := t.now()
	duration := now.Sub(t.last)
	t.last = now
	t.phases = append(t.phases, slog.Duration(phase, duration.Round(time.Millisecond)))
	if duration >= startupPhaseSlowThreshold {
		slog.Warn("server startup phase slow", "phase", phase, "duration", duration.Round(time.Millisecond))
	}
}

func (t *startupTimer) finish() {
	if t == nil {
		return
	}
	slog.Info("server startup timing",
		"total", t.now().Sub(t.started).Round(time.Millisecond),
		slog.Group("phases", t.phases...),
	)
}
