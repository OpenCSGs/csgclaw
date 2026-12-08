package driveworkspace

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/config"
	"csgclaw/internal/processgroup"
	"csgclaw/internal/winfsp"
)

var ErrMountParent = errors.New("cannot prepare the parent directory of the Drive mount point")

// PrepareParent makes the local parent directories needed for a Drive workspace.
// The mount point itself is prepared by the platform when the worker mounts Drive.
func (m *Manager) PrepareParent(ctx context.Context, options map[string]any) error {
	selection, err := Parse(options)
	if err != nil || selection.User == "" {
		return err
	}
	if _, err := selection.session(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err = m.prepareMountParent(selection.Point)
	return err
}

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
	for _, mounted := range m.agents {
		if !mounted.exited() && !samePath(mounted.Point, point) && within(mounted.Point, point) {
			return "", errors.New("choose a mount directory outside the current Drive mounts")
		}
	}
	if err := os.MkdirAll(filepath.Dir(point), 0700); err != nil {
		return "", fmt.Errorf("%w: %w", ErrMountParent, err)
	}
	return point, nil
}

// A mount may be shared by several local agents. The last agent releases it.
type Manager struct {
	mu     sync.Mutex
	agents map[string]*mount
}

type mount struct {
	Selection
	address, password string
	done              chan struct{}
}

func (m *Manager) Ensure(ctx context.Context, id string, options map[string]any) error {
	return m.EnsureWithTimeout(ctx, id, options, 0)
}

// EnsureWithTimeout excludes interactive driver installation from the mount timeout.
func (m *Manager) EnsureWithTimeout(ctx context.Context, id string, options map[string]any, mountTimeout time.Duration) error {
	selection, err := Parse(options)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" && selection.User != "" {
		if _, err := selection.session(); err != nil {
			return err
		}
		if _, err := executable(); err != nil {
			return err
		}
		if err := winfsp.Ensure(ctx); err != nil {
			return err
		}
	}
	if mountTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, mountTimeout)
		defer cancel()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if selection.User == "" {
		return m.release(ctx, id)
	}
	session, err := selection.session()
	if err != nil {
		return err
	}

	selection.identity = loginIdentity{session.Account.BaseURL, session.Account.UserUUID}
	selection.Point, err = m.prepareMountParent(selection.Point)
	if err != nil {
		return err
	}
	var existing *mount
	for owner, p := range m.agents {
		if samePath(p.Point, selection.Point) && p.Directory == selection.Directory && p.Connection == selection.Connection && p.UseServerModTime == selection.UseServerModTime {
			existing = p
			continue
		}
		if owner != id && !p.exited() && (within(p.Point, selection.Point) || within(selection.Point, p.Point)) {
			return errors.New("Drive mount directory is in use by another workspace")
		}
	}
	if existing != nil && !existing.exited() {
		if err := existing.ready(ctx); errors.Is(err, errDetached) {
			if err := existing.stop(ctx); err != nil {
				return err
			}
		} else if err != nil || existing == m.agents[id] {
			return err
		}
	}
	a, err := loadIAM(ctx, selection.Address, selection.workspaceName(), session)
	if err != nil {
		return err
	}
	if !a.allows(selection.Directory) {
		return errors.New("drive_directory_denied")
	}
	if m.agents[id] != existing {
		if err := m.release(ctx, id); err != nil {
			return err
		}
	}
	p := existing
	if p == nil || p.exited() {
		p, err = start(ctx, selection, a)
		if err != nil {
			return err
		}
		// All workers attached before an external unmount share the replacement.
		for owner, old := range m.agents {
			if old == existing {
				m.agents[owner] = p
			}
		}
	}
	if m.agents == nil {
		m.agents = make(map[string]*mount)
	}
	m.agents[id] = p
	return nil
}

func samePath(a, b string) bool {
	return a == b || (runtime.GOOS == "windows" && strings.EqualFold(a, b))
}
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (m *Manager) Release(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.release(ctx, id)
}
func (m *Manager) release(ctx context.Context, id string) error {
	p := m.agents[id]
	if p == nil {
		return nil
	}
	for owner, other := range m.agents {
		if owner != id && other == p {
			delete(m.agents, id)
			return nil
		}
	}
	if !p.exited() {
		if err := p.stop(ctx); err != nil {
			return err
		}
	}
	delete(m.agents, id)
	return nil
}

func (m *Manager) InactiveAccountOwners(ctx context.Context) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.agents) == 0 {
		return nil
	}
	session, err := currentSession()
	var ids []string
	for id, p := range m.agents {
		if err != nil || p.User != session.Account.UserID || p.identity != (loginIdentity{session.Account.BaseURL, session.Account.UserUUID}) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result error
	for id := range m.agents {
		result = errors.Join(result, m.release(context.Background(), id))
	}
	return result
}

func mountOptions(goos string) (string, map[string]any, map[string]any, error) {
	opts := map[string]any{}
	vfs := map[string]any{"CacheMode": "writes", "WriteBack": "0s", "PollInterval": "0s", "DirCacheTime": "250ms"}
	switch goos {
	case "darwin":
		opts["ExtraOptions"] = []string{"locallocks", "actimeo=1", "nonegnamecache"}
		vfs["DirCacheTime"] = "1s"
		return "nfsmount", opts, vfs, nil
	case "linux":
		opts["AttrTimeout"] = "250ms"
		return "mount2", opts, vfs, nil
	case "windows":
		opts["AttrTimeout"] = "0s"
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

func start(ctx context.Context, s Selection, a account) (*mount, error) {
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
	digest := sha256.Sum256([]byte(strings.Join([]string{s.Address, a.s3, s.User, s.remote(), s.Point}, "\x00")))
	cache = filepath.Join(cache, "csgclaw", "drive", fmt.Sprintf("%x", digest[:16]))
	if within(s.Point, cache) || within(cache, s.Point) {
		return nil, errors.New("mount directory overlaps the rclone cache")
	}
	p := &mount{Selection: s, password: rand.Text(), done: make(chan struct{})}
	args := []string{"rcd", "--rc-addr", "127.0.0.1:0", "--cache-dir", cache}
	if s.UseServerModTime {
		args = append(args, "--use-server-modtime")
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(a.environment(), "RCLONE_RC_USER=csgclaw", "RCLONE_RC_PASS="+p.password)
	// Discover the port actually bound by the child. Never forward its diagnostics or credentials.
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = write
	onExit, err := startControlProcess(cmd)
	if err != nil {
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
	mountArgs := map[string]any{"mountType": kind, "mountPoint": s.Point, "fs": s.remote(), "mountOpt": opts, "vfsOpt": vfs}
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
	return p, nil
}
