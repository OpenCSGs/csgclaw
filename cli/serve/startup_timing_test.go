package serve

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestStartupTimerNamesStalledPhaseBeforeItFinishes(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	var watchdogs []func()
	stopped := 0
	timer := newStartupTimerWithClock(
		func() time.Time { return now },
		func(d time.Duration, f func()) func() bool {
			if d != startupPhaseSlowThreshold {
				t.Fatalf("watchdog delay = %s", d)
			}
			watchdogs = append(watchdogs, f)
			return func() bool { stopped++; return true }
		},
	)
	timer.begin("load_config")
	now = now.Add(300 * time.Millisecond)
	timer.begin("im_service")
	if stopped != 1 || output.Len() != 0 {
		t.Fatalf("a fast phase should stop its watchdog silently: stopped=%d log=%s", stopped, output.String())
	}

	// The blocked phase is named while it is still running.
	watchdogs[1]()
	if !strings.Contains(output.String(), `msg="server startup phase still running" phase=im_service elapsed=2s`) {
		t.Fatalf("watchdog log = %s", output.String())
	}

	output.Reset()
	now = now.Add(3 * time.Minute)
	timer.finish()
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("log lines = %d, want slow phase warning and summary:\n%s", len(lines), output.String())
	}
	if !strings.Contains(lines[0], `msg="server startup phase slow" phase=im_service duration=3m0s`) {
		t.Fatalf("slow phase warning = %s", lines[0])
	}
	if !strings.Contains(lines[1], "total=3m0.3s phases.load_config=300ms phases.im_service=3m0s") {
		t.Fatalf("startup summary = %s", lines[1])
	}

	timer.begin("after_finish")
	timer.stop()
	timer.stop()
	if stopped != 3 {
		t.Fatalf("stop should cancel the pending watchdog once, stopped=%d", stopped)
	}

	var nilTimer *startupTimer
	nilTimer.begin("ignored")
	nilTimer.finish()
	nilTimer.stop()
}
