package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// The desktop app looks for this marker when repairing a stale Squirrel root stub.
const launcherMarker = "csgclaw-windows-launcher/v1"

func main() {
	os.Exit(run(os.Args[1:]))
}

func fail(root, message string) int {
	writeLauncherFailureLog(root, message)
	showError(message)
	return 1
}

func run(args []string) int {
	if len(args) == 1 && args[0] == "--csgclaw-launcher-version" {
		fmt.Fprintln(os.Stdout, launcherMarker)
		return 0
	}
	executablePath, err := os.Executable()
	if err != nil {
		return fail("", fmt.Sprintf("无法定位 CSGClaw 启动器，请重新安装 CSGClaw。\n\n%s", err))
	}
	root := filepath.Dir(executablePath)
	executableName := filepath.Base(executablePath)
	appDir, err := findLatestAppDir(root, executableName)
	if err != nil {
		return fail(root, fmt.Sprintf("CSGClaw 安装不完整，请重新安装 CSGClaw。\n\n%s", err))
	}
	target := filepath.Join(appDir, executableName)
	command := exec.Command(target, args...)
	// Squirrel's StubExecutable sets its working directory to the selected
	// app-<version> directory; keep that behavior for relative path lookups.
	command.Dir = appDir
	if err := command.Start(); err != nil {
		return fail(root, fmt.Sprintf("无法启动 CSGClaw，请重新安装 CSGClaw。\n\n%s", err))
	}
	// Match Squirrel's stub ordering: allow foreground, wait up to five
	// seconds for input idle, then return 0 without waiting for process exit.
	// Squirrel does not propagate the child's exit code either.
	allowSetForegroundWindow(command.Process.Pid)
	waitForInputIdle(command.Process.Pid)
	_ = command.Process.Release()
	return 0
}
