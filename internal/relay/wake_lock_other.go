//go:build !windows

package relay

import "context"

func acquireWindowsWakeLock(_ context.Context, lock *wakeLock) (*wakeLock, error) {
	lock.cancel()
	return nil, ErrKeepAwakeUnavailable
}
