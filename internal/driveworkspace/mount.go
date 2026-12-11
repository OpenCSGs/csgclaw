package driveworkspace

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/processgroup"
	"csgclaw/internal/winfsp"
)

var ErrUnmount = errors.New("drive_unmount_failed")

var ErrMountParent = errors.New("cannot prepare the parent directory of the Drive mount point")

// Resolve the existing ancestor before checking for overlaps or creating directories.
// Callers hold m.mu so a new mount cannot appear between the check and creation.
func (m *Manager) prepareMountParent(point string) (string, error) {
	ancestor := filepath.Dir(point)
	for {
		_, err := os.Lstat(ancestor)
		if err == nil {
			break
		}
		parent := filepath.Dir(ancestor)
		if !errors.Is(err, os.ErrNotExist) || parent == ancestor {
			return "", fmt.Errorf("%w: %w", ErrMountParent, err)
		}
		ancestor = parent
	}
	resolved, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrMountParent, err)
	}
	rel, err := filepath.Rel(ancestor, point)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrMountParent, err)
	}
	point = filepath.Join(resolved, rel)
	home, err := config.DefaultDir()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	if within(home, point) || within(point, home) {
		return "", errors.New("choose a mount directory outside the CSGClaw data directory")
	}
	for _, mounted := range m.mounts {
		if !mounted.exited() && !samePath(mounted.Point, point) && within(mounted.Point, point) {
			return "", errors.New("choose a mount directory outside the current Drive mounts")
		}
	}
	if err := os.MkdirAll(filepath.Dir(point), 0700); err != nil {
		return "", fmt.Errorf("%w: %w", ErrMountParent, err)
	}
	return point, nil
}

// Manager reuses the personal mount across tasks for the same account.
type Manager struct {
	mu     sync.Mutex
	mounts map[string]*mount
	page   atomic.Pointer[pageStartup]
}

type mount struct {
	PersonalDrive
	root              *os.Root
	address, password string
	done              chan struct{}
}

// Ensure mounts the signed-in account's Drive at its assigned local directory.
func (m *Manager) Ensure(ctx context.Context, driveID string) error {
	if runtime.GOOS == "windows" {
		drive, err := PersonalTaskDrive()
		if err != nil {
			return err
		}
		if drive.ID != driveID {
			return ErrAccountChanged
		}
		if _, err := executable(); err != nil {
			return err
		}
		if err := winfsp.Ensure(ctx); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureLocked(ctx, driveID)
}

func (m *Manager) ensureLocked(ctx context.Context, driveID string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// Driver installation may have outlived the login that started the mount.
	session, err := CurrentSession()
	if err != nil {
		return err
	}
	drive, err := session.PersonalDrive()
	if err != nil {
		return err
	}
	if drive.ID != driveID {
		return ErrAccountChanged
	}
	drive.Point, err = m.prepareMountParent(drive.Point)
	if err != nil {
		return err
	}
	if p := m.mounts[drive.ID]; p != nil && p.exited() {
		p.closeRoot()
	} else if p != nil {
		if err := p.ready(ctx); !errors.Is(err, errDetached) {
			if err == nil && p.root == nil {
				p.root, err = os.OpenRoot(p.Point)
			}
			return err
		}
		if err := p.stop(ctx); err != nil {
			return err
		}
	}
	a, err := loadIAM(ctx, session)
	if err != nil {
		return err
	}
	p, err := start(ctx, drive, a)
	if err != nil {
		return err
	}
	if m.mounts == nil {
		m.mounts = make(map[string]*mount)
	}
	m.mounts[drive.ID] = p
	return nil
}

func samePath(a, b string) bool {
	return a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b))
}
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (m *Manager) release(ctx context.Context, id string) error {
	p := m.mounts[id]
	if p == nil {
		return nil
	}
	if !p.exited() {
		if err := p.stop(ctx); err != nil {
			return err
		}
	}
	p.closeRoot()
	delete(m.mounts, id)
	return nil
}

// ChangeAccount holds the same lock as Ensure until the new login is visible.
func (m *Manager) ChangeAccount(ctx context.Context, next auth.Account, commit func() error) error {
	pageMounted, err := m.pageUsesMount(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var keep string
	if session, err := sessionForAccount(next); err == nil && next.UserUUID != "" {
		keep = session.driveID()
	}
	// A different login needs its own mount when startup selected mounted files.
	mountNext := false
	if pageMounted && keep != "" {
		current, err := CurrentSession()
		mountNext = err != nil || current.driveID() != keep
	}
	for id := range m.mounts {
		if id != keep {
			if err := m.release(ctx, id); err != nil {
				return fmt.Errorf("%w: %w", ErrUnmount, err)
			}
		}
	}
	if err := commit(); err != nil {
		return err
	}
	if mountNext {
		if err := m.ensureLocked(ctx, keep); err != nil {
			slog.Warn("Could not mount Drive for the new account", "error", err)
		}
	}
	return nil
}

func (m *Manager) Close() error {
	if startup := m.page.Load(); startup != nil {
		startup.cancel()
		<-startup.ready
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var result error
	for id := range m.mounts {
		result = errors.Join(result, m.release(context.Background(), id))
	}
	return result
}

func mountOptions(goos string) (string, map[string]any, map[string]any, error) {
	opts := map[string]any{}
	vfs := map[string]any{"CacheMode": "writes", "WriteBack": "2s", "PollInterval": "0s", "DirCacheTime": "2s"}
	switch goos {
	case "darwin":
		opts["ExtraOptions"] = []string{"locallocks", "actimeo=1", "nonegnamecache"}
		return "nfsmount", opts, vfs, nil
	case "linux":
		opts["AttrTimeout"] = "250ms"
		vfs["DirCacheTime"] = "250ms"
		return "mount2", opts, vfs, nil
	case "windows":
		opts["AttrTimeout"] = "1s"
		return "cmount", opts, vfs, nil
	default:
		return "", nil, nil, errors.New("unsupported Drive mount platform")
	}
}

func preparePoint(point string) error {
	info, err := os.Lstat(point)
	if errors.Is(err, os.ErrNotExist) {
		if runtime.GOOS == "windows" {
			return nil
		}
		return os.Mkdir(point, 0700)
	}
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return errors.New("WinFsp requires a new directory under an existing parent")
	}
	if !info.IsDir() {
		return errors.New("mount point must be an empty directory")
	}
	if mounted, err := alreadyMounted(point); err != nil {
		return err
	} else if mounted {
		return errors.New("mount point is already in use")
	}
	entries, err := os.ReadDir(point)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("choose an empty mount directory")
	}
	return nil
}

func start(ctx context.Context, s PersonalDrive, a account) (*mount, error) {
	kind, opts, vfs, err := mountOptions(runtime.GOOS)
	if err != nil {
		return nil, err
	}
	exe, err := executable()
	if err != nil {
		return nil, err
	}
	if err = preparePoint(s.Point); err != nil {
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(strings.Join([]string{s.ID, a.s3, a.Bucket, s.Point}, "\x00")))
	cache = filepath.Join(cache, "csgclaw", "drive", fmt.Sprintf("%x", digest[:16]))
	if within(s.Point, cache) || within(cache, s.Point) {
		return nil, errors.New("mount directory overlaps the rclone cache")
	}
	p := &mount{PersonalDrive: s, password: rand.Text(), done: make(chan struct{})}
	cmd := exec.Command(exe, "rcd", "--rc-addr", "127.0.0.1:0", "--cache-dir", cache,
		"--transfers", "10",
		"--s3-upload-cutoff", "32M",
		"--s3-upload-concurrency", "10",
	)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		cmd.Args = append(cmd.Args, "--use-server-modtime")
	}
	stopCredentials, err := a.configureRclone(cmd)
	if err != nil {
		return nil, err
	}
	cmd.Env = append(cmd.Env, "RCLONE_CONFIG_DRIVE_DIRECTORY_MARKERS=false", "RCLONE_RC_USER=csgclaw", "RCLONE_RC_PASS="+p.password)
	// Discover the port actually bound by the child. Never forward its diagnostics or credentials.
	read, write, err := os.Pipe()
	if err != nil {
		stopCredentials()
		return nil, err
	}
	cmd.Stderr = write
	onExit, err := startControlProcess(cmd)
	if err != nil {
		stopCredentials()
		read.Close()
		write.Close()
		return nil, err
	}
	write.Close()
	address := make(chan string, 1)
	go func() {
		defer read.Close()
		scanner := bufio.NewScanner(read)
		for scanner.Scan() {
			_, raw, ok := strings.Cut(scanner.Text(), "Serving remote control on ")
			if !ok {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(raw))
			if err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" {
				select {
				case address <- "http://" + u.Host:
				default:
				}
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		onExit()
		stopCredentials()
		close(p.done)
	}()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		_ = processgroup.Stop(cmd.Process.Pid, true)
		return nil, ctx.Err()
	case <-p.done:
		return nil, errors.New("rclone control service failed to start")
	case p.address = <-address:
	}
	mountArgs := map[string]any{"mountType": kind, "mountPoint": s.Point, "fs": a.remote(""), "mountOpt": opts, "vfsOpt": vfs}
	if err = p.call(ctx, "mount/mount", mountArgs, nil); err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = p.call(cleanup, "core/quit", nil, nil)
		select {
		case <-p.done:
		case <-cleanup.Done():
			_ = processgroup.Stop(cmd.Process.Pid, true)
		}
		switch runtime.GOOS {
		case "windows":
			return nil, fmt.Errorf("mount Drive with WinFsp: %w", err)
		case "linux":
			return nil, fmt.Errorf("mount Drive with FUSE 3 (check fusermount3 and /dev/fuse): %w", err)
		default:
			return nil, fmt.Errorf("mount Drive with the macOS NFS client: %w", err)
		}
	}
	p.root, err = os.OpenRoot(s.Point)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if stopErr := p.stop(cleanup); stopErr != nil {
			_ = processgroup.Stop(cmd.Process.Pid, true)
		}
		return nil, err
	}
	return p, nil
}

func (p *mount) closeRoot() {
	if p.root != nil {
		_ = p.root.Close()
		p.root = nil
	}
}
