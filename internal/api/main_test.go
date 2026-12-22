package api

import (
	"os"
	"testing"

	"csgclaw/internal/testhome"
)

// TestMain isolates every test in this package from the live user data
// directory. Tests here use the default auth store and the default agent
// files; on Windows os.UserHomeDir reads USERPROFILE and ignores HOME, so a
// test that only set HOME could write fixture credentials into the running
// desktop app's state. Point every platform home variable at a throwaway
// directory for the whole package.
func TestMain(m *testing.M) {
	os.Exit(testhome.Run(m))
}
