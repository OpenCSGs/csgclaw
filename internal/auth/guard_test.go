package auth

import (
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/config"
)

func TestRunningUnderTestBinaryDoesNotDependOnName(t *testing.T) {
	original := os.Args[0]
	os.Args[0] = "custom-auth-test.exe"
	defer func() { os.Args[0] = original }()
	if !runningUnderTestBinary() {
		t.Fatal("test binary was recognized only by its executable name")
	}
}

func TestGuardRefusesLiveStateWriteFromTestBinary(t *testing.T) {
	if startupHome == "" {
		t.Skip("home dir unavailable")
	}
	live := filepath.Join(startupHome, config.AppDirName, config.StateFileName)
	if err := guardLiveStateWrite(live); err == nil {
		t.Fatal("test binary was allowed to write the live auth state")
	}
	if err := guardLiveStateWrite(filepath.Join(startupHome, config.AppDirName, "nested", "credentials.json")); err == nil {
		t.Fatal("test binary was allowed to write another file under the live auth directory")
	}
	if err := guardLiveStateWrite(filepath.Join(t.TempDir(), "state.json")); err != nil {
		t.Fatalf("temporary path rejected: %v", err)
	}
}
