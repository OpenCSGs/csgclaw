package diagnostics

import (
	"bytes"
	"regexp"
	"time"
)

// ProcessExit is a public, process-scoped summary. Never carry stderr text,
// exception messages, environment values or the full user agent here.
type ProcessExit struct {
	Reason  string    `json:"reason"`
	Status  string    `json:"status,omitempty"`
	PID     int       `json:"pid,omitempty"`
	Version string    `json:"version,omitempty"`
	At      time.Time `json:"at"`
}

var allocationFailure = regexp.MustCompile(`^memory allocation of [0-9]+ bytes failed$`)

// Inspect only the child's stderr pipe, never an appended log from a previous
// process or RPC log entries that may contain quoted tool output.
func (l *StderrLog) observeFatalMarker(line []byte) {
	switch {
	case bytes.HasPrefix(line, []byte("thread '")) && bytes.Contains(line, []byte("' panicked at ")):
		l.fatalMarker = "rust_panic"
	case allocationFailure.Match(line):
		l.fatalMarker = "allocation_failed"
	default:
		return
	}
	l.fatalAt = time.Now()
}

// RecentFatalMarker is evidence only when the exit status also agrees.
func (l *StderrLog) RecentFatalMarker() string {
	if l == nil {
		return ""
	}
	select {
	case <-l.done:
		if time.Since(l.fatalAt) <= 3*time.Second {
			return l.fatalMarker
		}
	default:
	}
	return ""
}
