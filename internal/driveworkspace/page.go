package driveworkspace

import (
	"context"
	"errors"
	"log/slog"
	"os"
)

var ErrMountUnavailable = errors.New("drive_mount_unavailable")

type pageStartup struct {
	ready   chan struct{}
	cancel  context.CancelFunc
	mounted bool // immutable after ready is closed
}

// StartPage selects the file browser backend once, without delaying server startup.
func (m *Manager) StartPage(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	startup := &pageStartup{ready: make(chan struct{}), cancel: cancel}
	if !m.page.CompareAndSwap(nil, startup) {
		cancel()
		return
	}
	go func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		defer close(startup.ready)
		drive, err := PersonalTaskDrive()
		if err == nil {
			err = m.ensureLocked(ctx, drive.ID)
		}
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, ErrLoginRequired) && !errors.Is(err, ErrServiceUnavailable) {
				slog.Warn("Drive page is using remote file operations", "error", err)
			}
			return
		}
		startup.mounted = true
	}()
}

// FilesRoot returns a borrowed, bounded root. A nil root selects remote file
// operations for the page. A workspace request always requires a live mount.
func (m *Manager) FilesRoot(ctx context.Context, resource string, requireMount bool) (*os.Root, error) {
	drive, err := PersonalTaskDrive()
	if err != nil {
		return nil, err
	}
	if resource != "" && drive.ID != resource {
		return nil, ErrAccountChanged
	}
	if requireMount {
		if err := m.Ensure(ctx, drive.ID); err != nil {
			return nil, errors.Join(ErrMountUnavailable, err)
		}
	} else {
		mounted, err := m.pageUsesMount(ctx)
		if err != nil || !mounted {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.mounts[drive.ID]
	if p == nil || p.root == nil || p.exited() {
		return nil, ErrMountUnavailable
	}
	return p.root, nil
}

func (m *Manager) pageUsesMount(ctx context.Context) (bool, error) {
	startup := m.page.Load()
	if startup == nil {
		return false, nil
	}
	select {
	case <-startup.ready:
		return startup.mounted, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
