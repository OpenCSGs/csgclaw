package relay

import (
	"context"
	"runtime"

	"golang.org/x/sys/windows"
)

func acquireWindowsWakeLock(ctx context.Context, lock *wakeLock) (*wakeLock, error) {
	const continuous = 0x80000000
	const systemRequired = 0x00000001
	setState := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	ready := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(lock.done)
		result, _, _ := setState.Call(continuous | systemRequired)
		ready <- result != 0
		if result != 0 {
			<-ctx.Done()
			_, _, _ = setState.Call(continuous)
		}
	}()
	if !<-ready {
		lock.release()
		return nil, ErrKeepAwakeUnavailable
	}
	return lock, nil
}
