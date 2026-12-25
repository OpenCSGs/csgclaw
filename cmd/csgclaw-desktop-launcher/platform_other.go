//go:build !windows

package main

import (
	"fmt"
	"os"
)

func allowSetForegroundWindow(int) {}

func waitForInputIdle(int) {}

func writeLauncherFailureLog(string, string) {}

func showError(message string) {
	fmt.Fprintln(os.Stderr, message)
}
