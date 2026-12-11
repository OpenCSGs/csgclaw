package driveworkspace

import (
	"os/exec"

	"csgclaw/internal/processgroup"
)

func startControlProcess(cmd *exec.Cmd) (func(), error) {
	if err := processgroup.Start(cmd); err != nil {
		return nil, err
	}
	return func() { _ = processgroup.Stop(cmd.Process.Pid, false) }, nil
}
