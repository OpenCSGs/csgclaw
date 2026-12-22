package computeruse

import (
	"context"
	"os"
	"testing"
	"time"
)

// Exercise the actual stdio handshake without capturing the desktop or sending input.
func TestCuaDriverDirectRuntime(t *testing.T) {
	path := os.Getenv("CSGCLAW_TEST_CUA_DRIVER")
	if path == "" {
		t.Skip("set CSGCLAW_TEST_CUA_DRIVER to the bundled macOS driver")
	}
	driver := FindCuaDriver(path)
	if driver == nil {
		t.Fatal("driver executable not found")
	}
	defer driver.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	result, err := driver.call(ctx, "check_permissions", map[string]any{"prompt": false})
	if err != nil {
		t.Fatal(err)
	}
	var permissions struct {
		Source struct {
			Direct bool `json:"direct_runtime"`
		} `json:"source"`
		Accessibility   *bool `json:"accessibility"`
		ScreenRecording *bool `json:"screen_recording"`
	}
	if err := cuaDecode(result, &permissions); err != nil {
		t.Fatal(err)
	}
	if !permissions.Source.Direct || permissions.ScreenRecording == nil || permissions.Accessibility == nil {
		t.Fatal("expected the bundled direct runtime with host permission status")
	}
}

func TestWorkspaceFrontmostPID(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_CUA_DRIVER") == "" {
		t.Skip("requires a logged-in macOS desktop")
	}
	if workspaceFrontmostPID(t.Context()) == 0 {
		t.Fatal("no active application reported by NSWorkspace")
	}
}
