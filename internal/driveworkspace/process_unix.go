//go:build !windows

package driveworkspace

import (
	"os"
	"os/exec"

	"csgclaw/internal/processgroup"
)

// Keep a pipe open for the lifetime of the backend. EOF also stops rclone if
// the backend exits before its normal unmount hook runs.
func startControlProcess(cmd *exec.Cmd) (func(), error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	const supervise = `exec 3<&0
"$@" </dev/null 3<&- &
child=$!
(read unused <&3; kill -TERM "$child" 2>/dev/null) &
watcher=$!
wait "$child"
status=$?
kill "$watcher" 2>/dev/null
wait "$watcher" 2>/dev/null
exit "$status"`
	cmd.Args = append([]string{"sh", "-c", supervise, "csgclaw-drive"}, cmd.Args...)
	cmd.Path = "/bin/sh"
	cmd.Stdin = reader
	err = processgroup.Start(cmd)
	reader.Close()
	if err != nil {
		writer.Close()
		return nil, err
	}
	return func() { writer.Close() }, nil
}
