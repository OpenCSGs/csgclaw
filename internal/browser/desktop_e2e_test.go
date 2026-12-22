package browser

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestDesktopHostEndToEnd drives a real Electron-hosted view through the Go
// browser service. It is skipped unless a harness that runs an Electron main
// process with this package's BrowserControlServer exports its endpoint:
//
//	CSGCLAW_DESKTOP_E2E_RPC=http://127.0.0.1:PORT \
//	CSGCLAW_DESKTOP_E2E_TOKEN=... go test ./internal/browser -run DesktopHostEndToEnd
func TestDesktopHostEndToEnd(t *testing.T) {
	rpc := os.Getenv("CSGCLAW_DESKTOP_E2E_RPC")
	token := os.Getenv("CSGCLAW_DESKTOP_E2E_TOKEN")
	if rpc == "" || token == "" {
		t.Skip("set CSGCLAW_DESKTOP_E2E_RPC and CSGCLAW_DESKTOP_E2E_TOKEN")
	}
	t.Setenv(desktopRPCEnv, rpc)
	t.Setenv(desktopTokenEnv, token)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>e2e</title></head><body>
<h1>e2e ready</h1>
<button id="go" onclick="document.getElementById('out').textContent='clicked'">Run action</button>
<p id="out">idle</p>
<input id="name" aria-label="Name" value="">
</body></html>`)
	})
	page := httptest.NewServer(mux)
	defer page.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	s := New()
	defer s.Close()

	state, err := s.Open(ctx, "room-e2e", page.URL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if state.Host != "desktop" {
		t.Fatalf("host = %q, want desktop", state.Host)
	}

	snap := waitForContent(t, ctx, s, "room-e2e", state.ID, "e2e ready")
	buttonRef := refFor(snap.Content, "button", "Run action")
	inputRef := refFor(snap.Content, "textbox", "Name")
	if buttonRef == "" || inputRef == "" {
		t.Fatalf("missing refs in snapshot:\n%s", snap.Content)
	}

	if _, err := s.Run(ctx, "room-e2e", state.ID, Command{Action: "fill", Ref: inputRef, Text: "Ada"}); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if _, err := s.Run(ctx, "room-e2e", state.ID, Command{Action: "click", Ref: buttonRef}); err != nil {
		t.Fatalf("click: %v", err)
	}
	snap = waitForContent(t, ctx, s, "room-e2e", state.ID, "clicked")
	if !strings.Contains(snap.Content, `"Ada"`) {
		t.Fatalf("filled value missing:\n%s", snap.Content)
	}

	// Hidden views (panel not open yet) must still produce a real screenshot.
	frame, err := s.UserScreenshot(ctx, "room-e2e", state.ID, false, "")
	if err != nil {
		t.Fatalf("user screenshot: %v", err)
	}
	assertNotBlank(t, frame.Data)

	control, err := s.TakeControl(ctx, "room-e2e", state.ID)
	if err != nil {
		t.Fatalf("take control: %v", err)
	}
	if _, err := s.RunUser(ctx, "room-e2e", state.ID, Command{Action: "navigate", URL: page.URL}, control.Token); err != nil {
		t.Fatalf("user navigate: %v", err)
	}
	if _, err := s.RenewControl(ctx, "room-e2e", state.ID, control.Token); err != nil {
		t.Fatalf("renew: %v", err)
	}
	if _, err := s.ReleaseControl(ctx, "room-e2e", state.ID, control.Token); err != nil {
		t.Fatalf("release: %v", err)
	}
	snap = waitForContent(t, ctx, s, "room-e2e", state.ID, "e2e ready")
	buttonRef = refFor(snap.Content, "button", "Run action")
	if _, err := s.Run(ctx, "room-e2e", state.ID, Command{Action: "click", Ref: buttonRef}); err != nil {
		t.Fatalf("click after release: %v", err)
	}
	waitForContent(t, ctx, s, "room-e2e", state.ID, "clicked")
}

func waitForContent(t *testing.T, ctx context.Context, s *Service, room, id, want string) Snapshot {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		snap, err := s.Snapshot(ctx, room, id)
		if err == nil && strings.Contains(snap.Content, want) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q (last error %v)", want, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

var refLine = regexp.MustCompile(`^\[([^\]]+)\] (\S+) (".*")$`)

func refFor(content, role, name string) string {
	for _, line := range strings.Split(content, "\n") {
		m := refLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil || m[2] != role {
			continue
		}
		if strings.Trim(m[3], `"`) == name {
			return m[1]
		}
	}
	return ""
}

func assertNotBlank(t *testing.T, data []byte) {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("screenshot is not a PNG: %v", err)
	}
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		t.Fatal("screenshot is empty")
	}
	lit := 0
	for y := b.Min.Y; y < b.Max.Y; y += 7 {
		for x := b.Min.X; x < b.Max.X; x += 7 {
			r, g, bl, _ := img.At(x, y).RGBA()
			if r > 0x0800 || g > 0x0800 || bl > 0x0800 {
				lit++
			}
		}
	}
	if lit == 0 {
		t.Fatalf("screenshot of %dx%d is entirely black", b.Dx(), b.Dy())
	}
	if img.Bounds() != image.Rect(0, 0, b.Dx(), b.Dy()) {
		t.Fatalf("unexpected screenshot bounds %v", img.Bounds())
	}
}
