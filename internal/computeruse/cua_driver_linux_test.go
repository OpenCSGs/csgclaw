package computeruse

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestComputerUseCuaDriverManagedDesktop(t *testing.T) {
	path := os.Getenv("CSGCLAW_TEST_CUA_DRIVER")
	launcher := os.Getenv("CSGCLAW_TEST_DESKTOP_LAUNCHER")
	if launcher == "" {
		t.Skip("set CSGCLAW_TEST_DESKTOP_LAUNCHER to test the real Cua Driver in Xvfb")
	}
	driver := FindCuaDriver(path)
	if driver == nil {
		t.Fatal("driver executable not found")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	managed := NewManagedDriver(driver, launcher, ":99").(*ManagedDriver)
	session := New(managed)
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
		frame, err := session.Execute(ctx, "test-room", "agent", Command{Action: "screenshot", WindowID: windowID, ExpectedShare: shareID})
		if err != nil || frame.FrameRevision == 0 || len(frame.Data) == 0 {
			t.Fatalf("screenshot failed: frame=%d, bytes=%d, err=%v", frame.FrameRevision, len(frame.Data), err)
		}
		return frame.FrameRevision
	}
	capture(window.ID, windowShare)
	if _, err := session.Execute(ctx, "test-room", "agent", Command{Action: "clipboard_read", ExpectedShare: windowShare}); !errors.Is(err, ErrScope) {
		t.Fatalf("window share exposes desktop clipboard: %v", err)
	}
	if err := session.Stop("test-room", windowShare); err != nil {
		t.Fatal(err)
	}
	if err := session.Share(ctx, "test-room", 0); err != nil {
		t.Fatal(err)
	}
	fullShare := session.State("test-room").ShareID
	if _, err := session.Execute(ctx, "test-room", "agent", Command{Action: "screenshot", ExpectedShare: windowShare}); !errors.Is(err, ErrShareChanged) {
		t.Fatalf("old request could access a new share: %v", err)
	}
	act := func(cmd Command) Result {
		t.Helper()
		cmd.ExpectedShare = fullShare
		out, err := session.Execute(ctx, "test-room", "agent", cmd)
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

	// Read pasted text as data in a separate terminal, never as a shell command.
	terminal := exec.CommandContext(ctx, "xterm", "-xrm", "XTerm*VT100.translations: #override Ctrl <Key>V: insert-selection(CLIPBOARD)", "-e", "sh", "-c", `IFS= read -r input && printf '%s' "$input" > "$HOME/received"`)
	terminal.Env = managed.environment()
	if err := terminal.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Process.Kill(); _ = terminal.Wait() }()
	time.Sleep(500 * time.Millisecond)
	act(Command{Action: "type", Text: "CSGClaw input 42"})
	act(Command{Action: "key", Keys: []string{"enter"}})
	for i := 0; ; i++ {
		data, err := os.ReadFile(managed.dir + "/home/received")
		if err == nil && string(data) == "CSGClaw input 42" {
			break
		}
		if i >= 30 {
			t.Fatalf("terminal input %q, %v", data, err)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Observe actual X events in an isolated window. Cancel only after X11
	// reports button-down, so a pre-dispatch cancellation cannot pass.
	probe := exec.CommandContext(ctx, "xev", "-geometry", "600x500+200+100", "-event", "button", "-event", "keyboard", "-event", "focus")
	probe.Env = managed.environment()
	stdout, err := probe.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = probe.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = probe.Process.Kill(); _ = probe.Wait() }()
	dragCtx, cancelDrag := context.WithCancel(ctx)
	defer cancelDrag()
	events := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "ButtonPress event") {
				cancelDrag()
			}
			select {
			case events <- line:
			case <-ctx.Done():
				return
			}
		}
	}()
	wait := func(pattern string) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for {
			select {
			case line := <-events:
				if strings.Contains(line, pattern) {
					return
				}
			case <-timeout:
				t.Fatal("missing X11 event: " + pattern)
			}
		}
	}
	wait("FocusIn event")
	act(Command{Action: "key", Keys: []string{"a"}})
	wait("keysym 0x61, a")
	revision = capture(0, fullShare)
	_, err = session.Execute(dragCtx, "test-room", "agent", Command{Action: "drag", X: 400, Y: 300, ToX: 650, ToY: 450, FrameRevision: revision, ExpectedShare: fullShare})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("drag was not cancelled on press: %v", err)
	}
	wait("ButtonRelease event")
}
