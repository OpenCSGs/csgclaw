package winfsp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sync/singleflight"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var setup singleflight.Group

// Ensure shares the installer between pending mounts. A canceled request can leave
// independently while Windows Installer completes a user-approved installation.
func Ensure(ctx context.Context) error {
	result := setup.DoChan("WinFsp", func() (any, error) {
		return nil, ensureInstalled(ctx, installed, offerInstall)
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case r := <-result:
		return r.Err
	}
}

func installed() (bool, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\WinFsp`, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer key.Close()
	dir, _, err := key.GetStringValue("InstallDir")
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !filepath.IsAbs(dir) {
		return false, nil
	}
	dll := map[string]string{"amd64": "winfsp-x64.dll", "arm64": "winfsp-a64.dll", "386": "winfsp-x86.dll"}[runtime.GOARCH]
	info, err := os.Stat(filepath.Join(dir, "bin", dll))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

const confirmation = `
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
$text = 'Mounting your cloud drive requires WinFsp. Install it now? CSGClaw will continue mounting after setup.'
if ([System.Globalization.CultureInfo]::CurrentUICulture.TwoLetterISOLanguageName -eq 'zh') {
 $text = '挂载云盘需要 WinFsp。现在安装吗？安装完成后，CSGClaw 会继续挂载。'
}
if ([System.Windows.Forms.MessageBox]::Show($text, 'CSGClaw', 'YesNo', 'Question') -ne 'Yes') { exit 1223 }
`

func offerInstall(ctx context.Context) error {
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err != nil {
		return err
	}
	if session == 0 {
		return ErrUnavailable
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	file := filepath.Join(filepath.Dir(exe), InstallerName)
	// Keep the verified MSI open without write/delete sharing until msiexec finishes.
	path, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, os.ErrNotExist) {
		return ErrUnavailable
	}
	if err != nil {
		return err
	}
	msi := os.NewFile(uintptr(handle), file)
	defer msi.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, msi); err != nil {
		return err
	}
	if fmt.Sprintf("%x", sum.Sum(nil)) != InstallerSHA256 {
		return errors.New("bundled WinFsp installer checksum mismatch")
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	prompt := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-STA", "-Command", confirmation)
	prompt.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := prompt.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1223 {
			return ErrCanceled
		}
		return fmt.Errorf("show WinFsp installation prompt: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(system, "msiexec.exe"), "/i", file, "/norestart")
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return installerResult(exit.ExitCode())
		}
		return fmt.Errorf("start WinFsp installer: %w", err)
	}
	return nil
}
