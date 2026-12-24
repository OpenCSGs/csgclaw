package driveworkspace

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path"
	"time"
)

var ErrMountUnavailable = errors.New("drive_mount_unavailable")

type pageStartup struct {
	ready   chan struct{}
	cancel  context.CancelFunc
	mounted bool // guarded by Manager.mu
}

// StartPage attempts the initial mount without delaying server startup.
func (m *Manager) StartPage(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	startup := &pageStartup{ready: make(chan struct{}), cancel: cancel}
	if !m.page.CompareAndSwap(nil, startup) {
		cancel()
		return
	}
	go func() {
		defer close(startup.ready)
		// Expired grants may invoke ChangeAccount during refresh.
		drive, err := TaskDriveForRequest(ctx)
		if err == nil {
			m.mu.Lock()
			err = m.ensureLocked(ctx, drive)
			startup.mounted = err == nil
			m.mu.Unlock()
		}
		if err != nil && ctx.Err() == nil && !errors.Is(err, ErrLoginRequired) && !errors.Is(err, ErrServiceUnavailable) {
			slog.Warn("Drive page is using remote file operations", "error", err)
		}
	}()
}

// FilesRoot returns a borrowed, bounded root. A nil root selects remote file
// operations for the page. A workspace request always requires a live mount.
func (m *Manager) FilesRoot(ctx context.Context, session Session, resource string, requireMount bool) (*os.Root, error) {
	driveID := session.DriveID()
	if resource != "" && driveID != resource {
		return nil, ErrAccountChanged
	}
	if requireMount {
		drive, err := session.PersonalDrive()
		if err == nil {
			err = m.EnsureDrive(ctx, drive)
		}
		if err != nil {
			return nil, errors.Join(ErrMountUnavailable, err)
		}
	} else if err := m.waitForPage(ctx); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.mounts[session.accountKey()]
	if p != nil && p.root != nil && !p.exited() {
		// External unmounts can leave rclone running. Share one bounded readiness
		// check across page requests, including parallel uploads.
		if !requireMount && time.Since(p.checkedAt) >= pageCheckInterval {
			check, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = p.checkReady(check)
			cancel()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if !p.unavailable {
			return p.root, nil
		}
	}
	if requireMount {
		return nil, ErrMountUnavailable
	}
	return nil, nil
}

const pageCheckInterval = 3 * time.Second

func (p *mount) checkReady(ctx context.Context) error {
	err := p.ready(ctx)
	// A canceled page request says nothing about the mount. Cache control
	// timeouts so a delayed rclone cannot stall each upload in a batch.
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	p.checkedAt = time.Now()
	p.unavailable = err != nil
	return err
}

func (m *Manager) waitForPage(ctx context.Context) error {
	startup := m.page.Load()
	if startup == nil {
		return nil
	}
	select {
	case <-startup.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Direct multipart writes bypass the mounted directory cache. Refresh only
// the affected parent, without starting a mount or changing its lifetime.
func (m *Manager) RefreshUpload(ctx context.Context, session Session, target string) {
	m.mu.Lock()
	p := m.mounts[session.accountKey()]
	m.mu.Unlock()
	if p == nil || p.exited() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_ = p.call(ctx, "vfs/forget", map[string]any{"file": target}, nil)
	_ = p.call(ctx, "vfs/refresh", map[string]any{"dir": path.Dir(target)}, nil)
}
