package diagnostics

import (
	"testing"
	"time"
)

func TestFatalMarkerIsRecentAndProcessScoped(t *testing.T) {
	log := &StderrLog{done: make(chan struct{})}
	log.observeFatalMarker([]byte("tool failed: memory allocation of 1024 bytes failed"))
	log.observeFatalMarker([]byte("stderr: thread 'child' panicked at example"))
	if log.fatalMarker != "" {
		t.Fatal("quoted output was classified as fatal")
	}
	log.observeFatalMarker([]byte("memory allocation of 1024 bytes failed"))
	if log.RecentFatalMarker() != "" {
		t.Fatal("exposed marker before process drain")
	}
	close(log.done)
	if got := log.RecentFatalMarker(); got != "allocation_failed" {
		t.Fatal(got)
	}
	log.fatalAt = time.Now().Add(-time.Minute)
	if log.RecentFatalMarker() != "" {
		t.Fatal("reused a stale allocation failure")
	}
}
