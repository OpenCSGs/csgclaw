// Package testhome isolates tests that resolve the default user state directory.
package testhome

import (
	"fmt"
	"os"
	"testing"
)

// Run gives package-wide setup and tests without their own fixtures a disposable
// home. The test process exits after Run, so no user paths need to be restored.
func Run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "csgclaw-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(key, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

func Set(t testing.TB, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}
