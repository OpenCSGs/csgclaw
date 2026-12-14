package mcp

import (
	"os"
	"runtime"
	"testing"
)

// TestMain keeps every mcp test away from the live user data directory.
// On Windows os.UserHomeDir reads USERPROFILE and ignores HOME, so a test
// that sets only HOME would still write fixture credentials into the running
// desktop app's state and break its model connection.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "csgclaw-mcp-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		os.Setenv("USERPROFILE", home)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
