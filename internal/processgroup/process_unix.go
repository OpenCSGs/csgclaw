//go:build !windows

// Package processgroup manages the complete lifetime of a host command.
package processgroup

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func Start(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return cmd.Start()
}
func Stop(pid int, force bool) error {
	if pid <= 0 {
		return nil
	}
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	signalErr := syscall.Kill(-pid, signal)
	if errors.Is(signalErr, syscall.ESRCH) {
		return nil
	}
	if signalErr != nil && !errors.Is(signalErr, syscall.EPERM) {
		return signalErr
	}
	if signalErr != nil {
		// Darwin can return EPERM during reaping. Confirm exit without
		// resending the signal or masking a persistent permission failure.
		deadline := time.Now()
		if runtime.GOOS == "darwin" && force {
			deadline = deadline.Add(200 * time.Millisecond)
		}
		return waitForExit(pid, signalErr, deadline, Alive)
	}
	if !force {
		return nil
	}
	return waitForExit(pid, nil, time.Now().Add(5*time.Second), Alive)
}

func waitForExit(pid int, signalErr error, deadline time.Time, aliveGroup func(int) (bool, error)) error {
	for {
		alive, err := aliveGroup(pid)
		if err != nil {
			return err
		}
		if !alive {
			return nil
		}
		if !time.Now().Before(deadline) {
			if signalErr != nil {
				return signalErr
			}
			return fmt.Errorf("process group %d has not exited", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Exited children can remain as zombies until their parent reaps them. They no
// longer execute commands or access configuration and do not block cleanup.
func Alive(pid int) (bool, error) {
	if pid <= 0 {
		return false, nil
	}
	if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
		return false, nil
	} else if err != nil && !errors.Is(err, syscall.EPERM) {
		return false, err
	}
	data, err := exec.Command("ps", "-axo", "pgid=,stat=").Output()
	if err != nil {
		return false, fmt.Errorf("verify process group: %w", err)
	}
	group := strconv.Itoa(pid)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == group && !strings.HasPrefix(fields[1], "Z") {
			return true, nil
		}
	}
	return false, nil
}
