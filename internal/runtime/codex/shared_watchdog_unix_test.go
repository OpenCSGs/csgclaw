//go:build !windows

package codex

import (
	"syscall"
	"testing"
	"time"
)

func TestSharedNativeWatchdog(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	s := rt.sessionManager().(*appServerManager).shared
	s.probeEvery = 150 * time.Millisecond
	s.probeTimeout = 100 * time.Millisecond
	f.start(rt, "alice", "bob")
	old := rt.AppServerStatus()
	wait := func(check func(AppServerStatus) bool) {
		t.Helper()
		until := time.Now().Add(10 * time.Second)
		for !check(rt.AppServerStatus()) {
			if time.Now().After(until) {
				t.Fatalf("unexpected watchdog state: %+v", rt.AppServerStatus())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait(func(h AppServerStatus) bool { return h.LastHeartbeat != nil && h.Agents == 2 })
	// A model waiting on a slow response must not be mistaken for a hung host.
	result := f.run(f.ctx, rt, "alice", "slow")
	call := f.next(result)
	time.Sleep(750 * time.Millisecond)
	if h := rt.AppServerStatus(); h.State != "ready" || h.PID != old.PID || h.Restarts != 0 {
		t.Fatalf("false positive: %+v", h)
	}
	close(call.release)
	if r := <-result; r.Error != nil {
		t.Fatal(r.Error)
	}
	// Suspend only this disposable child. No user service is signalled.
	proc := s.manager.liveSession("rt-alice").cmd.Process
	if err := proc.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	defer proc.Signal(syscall.SIGCONT)
	wait(func(h AppServerStatus) bool { return h.State == "degraded" && h.MissedHeartbeats > 0 })
	wait(func(h AppServerStatus) bool { return h.State == "restarting" && h.NextRestart != nil })
	wait(func(h AppServerStatus) bool {
		return h.State == "ready" && h.PID != old.PID && h.Restarts == 1 && h.LastHeartbeat != nil && h.LastExitReason == "heartbeat_timeout"
	})
	f.success(rt, "bob", "watchdog-recovery")
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if h := rt.AppServerStatus(); h.State != "stopped" || h.PID != 0 {
		t.Fatalf("shutdown: %+v", h)
	}
}
