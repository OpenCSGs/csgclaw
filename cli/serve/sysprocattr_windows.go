//go:build windows

package serve

import (
	"syscall"

	"golang.org/x/sys/windows"
)

func backgroundServeSysProcAttr() *syscall.SysProcAttr {
	// The daemon is started from a GUI host: give it an invisible console so it
	// does not pop a terminal window, and its console children inherit that.
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}
