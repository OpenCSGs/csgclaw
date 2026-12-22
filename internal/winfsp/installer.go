// Package winfsp manages the Windows driver used by rclone directory mounts.
package winfsp

import (
	"context"
	"errors"
	"fmt"
)

const (
	InstallerName   = "winfsp-2.1.25156.msi"
	InstallerURL    = "https://github.com/winfsp/winfsp/releases/download/v2.1/" + InstallerName
	InstallerSHA256 = "073a70e00f77423e34bed98b86e600def93393ba5822204fac57a29324db9f7a"
)

var (
	ErrCanceled    = errors.New("drive_winfsp_install_canceled")
	ErrRestart     = errors.New("drive_winfsp_restart_required")
	ErrUnavailable = errors.New("drive_winfsp_unavailable")
)

func ensureInstalled(ctx context.Context, detected func() (bool, error), install func(context.Context) error) error {
	ready, err := detected()
	if err != nil || ready {
		return err
	}
	if err := install(ctx); err != nil {
		return err
	}
	ready, err = detected()
	if err != nil {
		return err
	}
	if !ready {
		return ErrUnavailable
	}
	return nil
}

func installerResult(code int) error {
	switch code {
	case 0:
		return nil
	case 1602, 1223:
		return ErrCanceled
	case 1641, 3010:
		return ErrRestart
	default:
		return fmt.Errorf("WinFsp installation failed (Windows Installer code %d)", code)
	}
}
