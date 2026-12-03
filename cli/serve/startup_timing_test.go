package serve

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestStartupTimerReportsSlowPhaseAndSummary(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	timer := newStartupTimerWithClock(func() time.Time { return now })
	now = now.Add(300 * time.Millisecond)
	timer.mark("load_config")
	now = now.Add(3 * time.Minute)
	timer.mark("im_service")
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

	var nilTimer *startupTimer
	nilTimer.mark("ignored")
	nilTimer.finish()
}
