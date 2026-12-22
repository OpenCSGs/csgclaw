package codex

import (
	"syscall"
	"testing"
)

func TestWorkerExitClassification(t *testing.T) {
	for _, tc := range []struct {
		os                     string
		code                   int64
		signal                 syscall.Signal
		marker, reason, status string
	}{
		{"windows", 0xC0000005, 0, "", "access_violation", "0xC0000005"},
		{"windows", -1073741515, 0, "", "missing_dll", "0xC0000135"},
		{"windows", 0xC00000FD, 0, "", "stack_overflow", "0xC00000FD"},
		{"windows", 0xC0000017, 0, "", "allocation_failed", "0xC0000017"},
		{"windows", 0xC0000374, 0, "", "heap_corruption", "0xC0000374"},
		{"windows", 3, 0, "allocation_failed", "allocation_failed", "3"},
		{"linux", -1, syscall.SIGABRT, "allocation_failed", "allocation_failed", "SIGABRT"},
		{"linux", -1, syscall.SIGABRT, "", "aborted", "SIGABRT"},
		{"linux", -1, syscall.SIGKILL, "allocation_failed", "killed", "SIGKILL"},
		{"linux", -1, syscall.SIGSEGV, "rust_panic", "access_violation", "SIGSEGV"},
		{"linux", 137, 0, "", "unknown", "137"},
		{"linux", 101, 0, "", "unknown", "101"},
		{"linux", 0, 0, "rust_panic", "early_exit", "0"},
	} {
		reason, status := classifyWorkerExit(tc.os, int(tc.code), tc.signal, tc.marker)
		if reason != tc.reason || status != tc.status {
			t.Errorf("%+v: got %s %s", tc, reason, status)
		}
	}
}

func TestCodexExitVersionStripsHostData(t *testing.T) {
	if got := codexServerVersion([]byte(`{"userAgent":"Codex Desktop/0.167.1 (Private OS) (csgclaw-agent-sdk; 0.1.0)"}`)); got != "0.167.1" {
		t.Fatal(got)
	}
	if got := codexServerVersion([]byte(`{"userAgent":"unknown /secret/0.1.0"}`)); got != "" {
		t.Fatal(got)
	}
}
