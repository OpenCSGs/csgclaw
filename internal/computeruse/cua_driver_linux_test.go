package computeruse

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestComputerUseCuaDriverManagedDesktop(t *testing.T) {
	path := os.Getenv("CSGCLAW_TEST_CUA_DRIVER")
	launcher := os.Getenv("CSGCLAW_TEST_DESKTOP_LAUNCHER")
	if path == "" || launcher == "" {
		t.Skip("set CSGCLAW_TEST_CUA_DRIVER and CSGCLAW_TEST_DESKTOP_LAUNCHER to test the real Cua Driver in Xvfb")
	}
	driver := FindCuaDriver(path)
	if driver == nil {
		t.Fatal("driver executable not found")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	session := New(NewManagedDriver(driver, launcher, ":99"))
	t.Cleanup(session.Close)

	var windows []struct {
		ID        uint32 `json:"id"`
		Selection string `json:"selection"`
	}
	for range 20 {
		data, err := session.ListWindows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &windows); err != nil {
			t.Fatal(err)
		}
		if len(windows) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(windows) == 0 || windows[0].Selection == "" {
		t.Fatalf("missing selectable Xvfb test window: %+v", windows)
	}
	window := windows[0]
	if _, err := session.ShareSelected(ctx, "test-room", window.ID, "expired selection"); !errors.Is(err, ErrWindowGone) {
		t.Fatalf("invalid selection was not refused: %v", err)
	}
	windowShare, err := session.ShareSelected(ctx, "test-room", window.ID, window.Selection)
	if err != nil {
		t.Fatal(err)
	}
	capture := func(windowID uint32, shareID string) uint64 {
		t.Helper()
		frame, err := session.Execute(ctx, "test-room", "", "agent", Command{Action: "screenshot", WindowID: windowID, ExpectedShare: shareID})
		if err != nil || frame.FrameRevision == 0 || len(frame.Data) == 0 {
			t.Fatalf("screenshot failed: frame=%d, bytes=%d, err=%v", frame.FrameRevision, len(frame.Data), err)
		}
		return frame.FrameRevision
	}
	capture(window.ID, windowShare)
	if _, err := session.Execute(ctx, "test-room", "", "agent", Command{Action: "clipboard_read", ExpectedShare: windowShare}); !errors.Is(err, ErrScope) {
		t.Fatalf("window share exposes desktop clipboard: %v", err)
	}
	if err := session.Stop("test-room", windowShare); err != nil {
		t.Fatal(err)
	}
	if err := session.Share(ctx, "test-room", 0); err != nil {
		t.Fatal(err)
	}
	fullShare := session.State("test-room").ShareID
	if _, err := session.Execute(ctx, "test-room", "", "agent", Command{Action: "screenshot", ExpectedShare: windowShare}); !errors.Is(err, ErrShareChanged) {
		t.Fatalf("old request could access a new share: %v", err)
	}
	act := func(cmd Command) Result {
		t.Helper()
		cmd.ExpectedShare = fullShare
		out, err := session.Execute(ctx, "test-room", "", "agent", cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd.Action, err)
		}
		return out
	}
	revision := capture(0, fullShare)
	act(Command{Action: "drag", X: 80, Y: 90, ToX: 110, ToY: 120, FrameRevision: revision})
	act(Command{Action: "clipboard_write", Text: "CSGClaw fixture"})
	if got := string(act(Command{Action: "clipboard_read"}).Data); got != "CSGClaw fixture" {
		t.Fatalf("unexpected clipboard value: %q", got)
	}
}
