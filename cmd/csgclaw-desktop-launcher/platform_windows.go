//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	synchronize                    = 0x00100000
	processQueryLimitedInformation = 0x00001000
	inputIdleTimeoutMilliseconds   = 5000
	errorIconFlag                  = 0x10
	launcherLogMaxBytes            = 256 * 1024
)

var (
	user32                 = syscall.NewLazyDLL("user32.dll")
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procAllowSetForeground = user32.NewProc("AllowSetForegroundWindow")
	procMessageBoxW        = user32.NewProc("MessageBoxW")
	procWaitForInputIdle   = user32.NewProc("WaitForInputIdle")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procCloseHandle        = kernel32.NewProc("CloseHandle")
)

func allowSetForegroundWindow(pid int) {
	if procAllowSetForeground.Find() != nil {
		return
	}
	_, _, _ = procAllowSetForeground.Call(uintptr(pid))
}

func waitForInputIdle(pid int) {
	if procWaitForInputIdle.Find() != nil || procOpenProcess.Find() != nil || procCloseHandle.Find() != nil {
		return
	}
	handle, _, _ := procOpenProcess.Call(synchronize|processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		return
	}
	defer procCloseHandle.Call(handle)
	_, _, _ = procWaitForInputIdle.Call(handle, uintptr(inputIdleTimeoutMilliseconds))
}

func showError(message string) {
	if procMessageBoxW.Find() != nil {
		return
	}
	text, textErr := syscall.UTF16PtrFromString(message)
	title, titleErr := syscall.UTF16PtrFromString("CSGClaw")
	if textErr != nil || titleErr != nil {
		return
	}
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), uintptr(errorIconFlag))
}

type launcherFailureRecord struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Event     string `json:"event"`
	Message   string `json:"message"`
}

// writeLauncherFailureLog records startup failures before the Electron main
// process can create its own logger. The user cache directory is writable for
// per-user and per-machine Squirrel installs; the install root is a fallback.
func writeLauncherFailureLog(root, message string) {
	record := launcherFailureRecord{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Level:     "ERROR",
		Event:     "launcher-startup-failed",
		Message:   message,
	}
	line, err := json.Marshal(record)
	if err != nil {
		return
	}
	line = append(line, '\n')

	var candidates []string
	if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
		candidates = append(candidates, filepath.Join(cacheDir, "CSGClaw", "launcher.log"))
	}
	if root != "" {
		candidates = append(candidates, filepath.Join(root, "csgclaw-launcher.log"))
	}
	for _, logPath := range candidates {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			continue
		}
		rotateLauncherLogIfNeeded(logPath, len(line))
		file, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			continue
		}
		_, writeErr := file.Write(line)
		closeErr := file.Close()
		if writeErr == nil && closeErr == nil {
			return
		}
	}
}

func rotateLauncherLogIfNeeded(logPath string, incomingBytes int) {
	info, err := os.Stat(logPath)
	if err != nil || info.IsDir() || info.Size()+int64(incomingBytes) <= launcherLogMaxBytes {
		return
	}
	previousPath := strings.TrimSuffix(logPath, ".log") + ".previous.log"
	_ = os.Remove(previousPath)
	_ = os.Rename(logPath, previousPath)
}
