//go:build linux

package computeruse

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// ManagedDriver owns the virtual desktop of one isolated server instance.
type ManagedDriver struct {
	driver   *CuaDriver
	Launcher string
	Display  string

	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{}
	dir  string
}

func (d *ManagedDriver) Execute(ctx context.Context, command Command) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.start(ctx); err != nil {
		return nil, err
	}
	d.driver.environment = d.environment()
	return d.driver.Execute(ctx, command)
}

func (d *ManagedDriver) environment() []string {
	// Last definitions win in exec.Cmd.Env.
	return append(desktopEnvironment(),
		"DISPLAY="+d.Display, "XAUTHORITY="+filepath.Join(d.dir, "Xauthority"),
		"HOME="+filepath.Join(d.dir, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(d.dir, "home", ".config"),
		"DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(d.dir, "bus"),
		"XDG_SESSION_TYPE=x11", "WAYLAND_DISPLAY=")
}

func (d *ManagedDriver) start(ctx context.Context) error {
	if d.cmd != nil {
		select {
		case <-d.done:
			d.stop()
		default:
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "csgclaw-desktop-")
	if err != nil {
		return err
	}
	d.dir = dir
	cmd := exec.Command(d.Launcher, dir)
	cmd.Env = d.environment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		d.stop()
		return err
	}
	d.cmd, d.done = cmd, make(chan struct{})
	done := d.done
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	ready, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			return nil
		}
		select {
		case <-done:
			d.stop()
			return errors.New("virtual desktop exited during startup")
		case <-ready.Done():
			d.stop()
			return ready.Err()
		case <-tick.C:
		}
	}
}

func (d *ManagedDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stop()
	return nil
}

func (d *ManagedDriver) stop() {
	_ = d.driver.Close()
	if d.cmd != nil {
		pid := d.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		select {
		case <-d.done:
		case <-time.After(time.Second):
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			<-d.done
		}
		d.cmd, d.done = nil, nil
	}
	if d.dir != "" {
		_ = os.RemoveAll(d.dir)
		d.dir = ""
	}
}

func NewManagedDriver(driver *CuaDriver, launcher, display string) Driver {
	return &ManagedDriver{driver: driver, Launcher: launcher, Display: display}
}
