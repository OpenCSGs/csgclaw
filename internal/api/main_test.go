package api

import (
	"os"
	"runtime"
	"testing"
)

// TestMain isolates every test in this package from the live user data
// directory. Tests here use the default auth store and the default agent
// files; on Windows os.UserHomeDir reads USERPROFILE and ignores HOME, so a
// test that only set HOME could write fixture credentials into the running
// desktop app's state. Point every platform home variable at a throwaway
// directory for the whole package.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "csgclaw-api-home-")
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
