package relay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"time"
)

var ErrKeepAwakeUnavailable = errors.New("could not prevent device sleep on this host")

type wakeLock struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func wakeLockSupported() bool {
	_, err := exec.LookPath("systemd-inhibit")
	return runtime.GOOS == "darwin" || runtime.GOOS == "windows" || runtime.GOOS == "linux" && err == nil
}

func acquireWakeLock(ctx context.Context) (*wakeLock, error) {
	runCtx, cancel := context.WithCancel(ctx)
	lock := &wakeLock{cancel: cancel, done: make(chan struct{})}
	var cmd *exec.Cmd
	var ready io.ReadCloser
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(runCtx, "/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	case "linux":
		cmd = exec.CommandContext(runCtx, "systemd-inhibit", "--what=idle:sleep", "--mode=block", "--who=CSGClaw", "--why=AgenticHub connection",
			"/bin/sh", "-c", "printf 'ready\\n'; exec cat")
		input, err := cmd.StdinPipe()
		if err != nil {
			cancel()
			return nil, ErrKeepAwakeUnavailable
		}
		lock.cancel = func() {
			_ = input.Close() // Also terminates the child if systemd-inhibit forks.
			cancel()
		}
		ready, err = cmd.StdoutPipe()
		if err != nil {
			lock.cancel()
			return nil, ErrKeepAwakeUnavailable
		}
	case "windows":
		return acquireWindowsWakeLock(runCtx, lock)
	default:
		cancel()
		return nil, ErrKeepAwakeUnavailable
	}
	if err := cmd.Start(); err != nil {
		lock.cancel()
		return nil, ErrKeepAwakeUnavailable
	}
	if ready != nil {
		result := make(chan bool, 1)
		go func() {
			line, err := bufio.NewReader(ready).ReadString('\n')
			result <- err == nil && line == "ready\n"
		}()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		ok := false
		select {
		case ok = <-result:
		case <-timer.C:
		case <-runCtx.Done():
		}
		if !ok {
			lock.cancel()
			_ = cmd.Wait()
			return nil, ErrKeepAwakeUnavailable
		}
		go func() {
			<-runCtx.Done()
			lock.cancel()
		}()
		go func() {
			_ = cmd.Wait()
			close(lock.done)
		}()
		return lock, nil
	}
	go func() {
		_ = cmd.Wait()
		close(lock.done)
	}()
	// Detect immediate failure (for example, a missing logind session).
	timer := time.NewTimer(200 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-lock.done:
	case <-ctx.Done():
	case <-timer.C:
		return lock, nil
	}
	lock.release()
	return nil, ErrKeepAwakeUnavailable
}

func (lock *wakeLock) release() {
	lock.cancel()
	<-lock.done
}
