package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
)

func (live *liveSession) markStopping(reason string) {
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.stopReason == "" {
		live.stopReason = reason
	}
}

// The handshake user agent also contains host information. Expose only the
// version of the running binary, which can differ from the bundled version.
var codexVersionPattern = regexp.MustCompile(`^[^/\r\n]{1,80}/([0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5})(?:[-+ (]|$)`)

func codexServerVersion(info json.RawMessage) string {
	var h struct {
		UserAgent string `json:"userAgent"`
	}
	if json.Unmarshal(info, &h) == nil {
		if m := codexVersionPattern.FindStringSubmatch(h.UserAgent); m != nil {
			return m[1]
		}
	}
	return ""
}

func workerExitFailure(state *os.ProcessState, stop, marker, version string, at time.Time) *contract.TurnError {
	exit := &diagnostics.ProcessExit{Reason: "unknown", At: at, Version: version}
	failure := &contract.TurnError{Code: contract.ErrorRuntimeExited, Message: "codex app-server exited", RuntimeExit: exit}
	if state == nil {
		return failure
	}
	exit.PID = state.Pid()
	code := state.ExitCode()
	var sig syscall.Signal
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		sig = status.Signal()
		failure.Message += " " + state.String()
	} else {
		failure.ExitCode = &code
		failure.Message += fmt.Sprintf(" with code %d", code)
	}
	exit.Reason, exit.Status = classifyWorkerExit(runtime.GOOS, code, sig, marker)
	if stop != "" {
		exit.Reason = stop
	}
	failure.Message += " (" + exit.Reason + ")"
	return failure
}

func classifyWorkerExit(platform string, code int, sig syscall.Signal, marker string) (string, string) {
	status := strconv.Itoa(code)
	if platform == "windows" {
		// Preserve the exception bits also on 32-bit Windows.
		if uint32(code) >= 0x80000000 {
			status = fmt.Sprintf("0x%08X", uint32(code))
		}
		switch uint32(code) {
		case 0xC0000005:
			return "access_violation", status
		case 0xC0000135:
			return "missing_dll", status
		case 0xC0000017:
			return "allocation_failed", status
		case 0xC00000FD:
			return "stack_overflow", status
		case 0xC0000374:
			return "heap_corruption", status
		}
	}
	switch sig {
	case syscall.SIGKILL:
		return "killed", "SIGKILL"
	case syscall.SIGTERM:
		return "terminated", "SIGTERM"
	case syscall.SIGSEGV:
		return "access_violation", "SIGSEGV"
	case syscall.SIGBUS:
		return "bus_error", "SIGBUS"
	case syscall.SIGABRT:
		status = "SIGABRT"
	case 0:
		if code == 0 {
			return "early_exit", status
		}
	default:
		return "signal", fmt.Sprintf("signal %d", sig)
	}
	// A status alone (e.g. 101 or 137) cannot establish a panic or OOM.
	if sig == syscall.SIGABRT || code == 101 || (platform == "windows" && code == 3) {
		if marker == "rust_panic" || marker == "allocation_failed" {
			return marker, status
		}
	}
	if sig == syscall.SIGABRT {
		return "aborted", status
	}
	return "unknown", status
}
