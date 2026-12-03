package apps

import (
	"sync"
	"time"
)

// mcpFailureLogInterval bounds how often a persistently failing App connection
// is reported. Reconnect loops retry far more often than operators need to see.
const mcpFailureLogInterval = 10 * time.Minute

var mcpFailureLogs = newFailureLogLimiter(mcpFailureLogInterval, time.Now)

type failureLogLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	now      func() time.Time
	// Keyed by Agent and App so a successful connection clears every stage.
	entries map[string]map[string]*failureLogEntry
}

type failureLogEntry struct {
	lastLogged time.Time
	repeated   int
}

func newFailureLogLimiter(interval time.Duration, now func() time.Time) *failureLogLimiter {
	return &failureLogLimiter{interval: interval, now: now, entries: make(map[string]map[string]*failureLogEntry)}
}

// observe records one failure and reports whether it should be logged, along
// with how many identical failures were skipped since the previous log line.
func (l *failureLogLimiter) observe(owner, failure string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	failures := l.entries[owner]
	if failures == nil {
		failures = make(map[string]*failureLogEntry)
		l.entries[owner] = failures
	}
	entry := failures[failure]
	if entry == nil {
		failures[failure] = &failureLogEntry{lastLogged: now}
		return true, 0
	}
	if now.Sub(entry.lastLogged) < l.interval {
		entry.repeated++
		return false, 0
	}
	repeated := entry.repeated
	entry.lastLogged = now
	entry.repeated = 0
	return true, repeated
}

func (l *failureLogLimiter) reset(owner string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, owner)
}

func mcpFailureLogOwner(agentID, appID string) string {
	return agentID + "\x00" + appID
}
