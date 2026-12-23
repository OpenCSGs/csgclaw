package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestDesktopHostEndToEnd drives real Electron-hosted views through the Go
// browser service without mounting any frontend panel. It is skipped unless a
// harness that runs an Electron main process with BrowserControlServer exports
// its endpoint:
//
//	CSGCLAW_DESKTOP_E2E_RPC=http://127.0.0.1:PORT \
//	CSGCLAW_DESKTOP_E2E_TOKEN=... go test -v ./internal/browser -run TestDesktopHostEndToEnd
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
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Start</title></head><body><h1>Start page</h1></body></html>`)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/dest", http.StatusFound)
	})
	mux.HandleFunc("/dest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Dest</title></head><body><h1 id="sec">Destination page</h1></body></html>`)
	})
	mux.HandleFunc("/spa/a", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>SPA</title></head><body>
<h1 id="route">route-a</h1>
<button id="go-b" onclick="history.pushState({}, '', '/spa/b'); document.getElementById('route').textContent='route-b';">Go B</button>
<script>window.addEventListener('popstate', () => { document.getElementById('route').textContent = location.pathname === '/spa/a' ? 'route-a' : 'route-b'; });</script>
</body></html>`)
	})
	mux.HandleFunc("/storage/write", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "agent_session", Value: "room-a-secret", Path: "/"})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Write</title></head><body><script>localStorage.setItem('agent_key','room-a-value');</script><h1>Storage written</h1></body></html>`)
	})
	mux.HandleFunc("/storage/read", func(w http.ResponseWriter, r *http.Request) {
		cookieVal := "none"
		if c, err := r.Cookie("agent_session"); err == nil {
			cookieVal = c.Value
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><title>Read</title></head><body>
<h1 id="state">loading</h1>
<script>document.getElementById('state').textContent='ls=' + (localStorage.getItem('agent_key') || 'none') + ';cookie=%s';</script>
</body></html>`, cookieVal)
	})
	page := httptest.NewServer(mux)
	defer page.Close()

	t.Run("unmounted_panel_click_fill_and_screenshot", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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
		if state.CanGoBack {
			t.Fatalf("initial Open should not report can_go_back=true")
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

		// Hidden views (panel not open yet) must still produce real viewport and full-page screenshots.
		frame, err := s.UserScreenshot(ctx, "room-e2e", state.ID, false, "")
		if err != nil {
			t.Fatalf("user screenshot: %v", err)
		}
		assertNotBlank(t, frame.Data)
		fullFrame, err := s.UserScreenshot(ctx, "room-e2e", state.ID, true, "")
		if err != nil {
			t.Fatalf("full-page user screenshot while hidden: %v", err)
		}
		assertNotBlank(t, fullFrame.Data)

		// Control ownership: unauthorized RunUser fails, valid lease succeeds, release restores Agent control.
		if _, err := s.RunUser(ctx, "room-e2e", state.ID, Command{Action: "reload"}, ""); !errors.Is(err, ErrControlRequired) {
			t.Fatalf("unauthorized user reload = %v, want ErrControlRequired", err)
		}
		control, err := s.TakeControl(ctx, "room-e2e", state.ID)
		if err != nil {
			t.Fatalf("take control: %v", err)
		}
		if _, err := s.RunUser(ctx, "room-e2e", state.ID, Command{Action: "reload"}, "wrong-token"); !errors.Is(err, ErrControlRequired) {
			t.Fatalf("wrong-token reload = %v, want ErrControlRequired", err)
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
	})

	t.Run("cross_document_and_302_redirect_navigation", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s := New()
		defer s.Close()

		state, err := s.Open(ctx, "room-nav", page.URL+"/start")
		if err != nil {
			t.Fatalf("open /start: %v", err)
		}
		waitForContent(t, ctx, s, "room-nav", state.ID, "Start page")

		navCtx, navCancel := context.WithTimeout(ctx, 10*time.Second)
		defer navCancel()
		if _, err := s.Run(navCtx, "room-nav", state.ID, Command{Action: "navigate", URL: page.URL + "/dest"}); err != nil {
			t.Fatalf("cross-document navigate /start -> /dest failed: %v", err)
		}
		waitForContent(t, ctx, s, "room-nav", state.ID, "Destination page")

		// Same-document hash navigation must also return cleanly without loaderId.
		if _, err := s.Run(navCtx, "room-nav", state.ID, Command{Action: "navigate", URL: page.URL + "/dest#sec"}); err != nil {
			t.Fatalf("same-document navigate failed: %v", err)
		}

		// Same-document SPA history.pushState back navigation must resolve without loaderId change.
		spaState, err := s.Open(ctx, "room-nav-spa", page.URL+"/spa/a")
		if err != nil {
			t.Fatalf("open /spa/a: %v", err)
		}
		spaSnap := waitForContent(t, ctx, s, "room-nav-spa", spaState.ID, "route-a")
		goBRef := refFor(spaSnap.Content, "button", "Go B")
		if goBRef == "" {
			t.Fatalf("missing Go B ref:\n%s", spaSnap.Content)
		}
		if _, err := s.Run(ctx, "room-nav-spa", spaState.ID, Command{Action: "click", Ref: goBRef}); err != nil {
			t.Fatalf("click Go B: %v", err)
		}
		waitForContent(t, ctx, s, "room-nav-spa", spaState.ID, "route-b")
		backCtx, backCancel := context.WithTimeout(ctx, 5*time.Second)
		defer backCancel()
		if _, err := s.Run(backCtx, "room-nav-spa", spaState.ID, Command{Action: "back"}); err != nil {
			t.Fatalf("SPA pushState back failed: %v", err)
		}
		waitForContent(t, ctx, s, "room-nav-spa", spaState.ID, "route-a")

		// Initial Open hitting a 302 redirect must not time out.
		redirCtx, redirCancel := context.WithTimeout(ctx, 10*time.Second)
		defer redirCancel()
		redirState, err := s.Open(redirCtx, "room-nav-redir", page.URL+"/redirect")
		if err != nil {
			t.Fatalf("open /redirect (302) failed: %v", err)
		}
		if !strings.HasSuffix(redirState.URL, "/dest") {
			t.Fatalf("redirected URL = %q, want suffix /dest", redirState.URL)
		}
		waitForContent(t, ctx, s, "room-nav-redir", redirState.ID, "Destination page")
	})

	t.Run("storage_isolation_across_rooms_and_reopen", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s := New()
		defer s.Close()

		a, err := s.Open(ctx, "room-a", page.URL+"/storage/write")
		if err != nil {
			t.Fatalf("open room-a write: %v", err)
		}
		waitForContent(t, ctx, s, "room-a", a.ID, "Storage written")

		// Within the same session, localStorage and cookies are preserved.
		if _, err := s.Run(ctx, "room-a", a.ID, Command{Action: "navigate", URL: page.URL + "/storage/read"}); err != nil {
			t.Fatalf("navigate room-a read: %v", err)
		}
		waitForContent(t, ctx, s, "room-a", a.ID, "ls=room-a-value;cookie=room-a-secret")

		// Another room must NOT see room-a's localStorage or cookies.
		b, err := s.Open(ctx, "room-b", page.URL+"/storage/read")
		if err != nil {
			t.Fatalf("open room-b read: %v", err)
		}
		waitForContent(t, ctx, s, "room-b", b.ID, "ls=none;cookie=none")

		// Closing room-a and opening a new session in room-a must start clean.
		if err := s.CloseSession(ctx, "room-a", a.ID); err != nil {
			t.Fatalf("close room-a: %v", err)
		}
		reopened, err := s.Open(ctx, "room-a", page.URL+"/storage/read")
		if err != nil {
			t.Fatalf("reopen room-a read: %v", err)
		}
		waitForContent(t, ctx, s, "room-a", reopened.ID, "ls=none;cookie=none")
	})

	t.Run("egress_policy_blocks_and_allows", func(t *testing.T) {
		var privateHits atomic.Int32
		privateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			privateHits.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<h1>PRIVATE-MARKER</h1>")
		}))
		defer privateSrv.Close()

		publicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirect-private" {
				http.Redirect(w, r, "http://private.test/redirect-target", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<h1>Public page</h1><iframe src="http://private.test/frame"></iframe><img src="http://private.test/img"><script src="http://private.test/script"></script><script>fetch('http://private.test/fetch').catch(()=>{})</script>`)
		}))
		defer publicSrv.Close()

		// 1) Private networks denied: initial navigation, redirect and subresources are all blocked.
		t.Setenv(PrivateNetworkEnv, "false")
		deniedSvc := New()
		defer deniedSvc.Close()
		deniedSvc.policy.lookup = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			switch host {
			case "private.test":
				return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
			case "public.test":
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			default:
				return net.DefaultResolver.LookupNetIP(ctx, network, host)
			}
		}
		deniedSvc.policy.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			switch {
			case strings.HasPrefix(address, "8.8.8.8:"):
				return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(publicSrv.URL, "http://"))
			case strings.HasPrefix(address, "10.0.0.1:"):
				return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(privateSrv.URL, "http://"))
			default:
				return nil, ErrEgressDenied
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := deniedSvc.Open(ctx, "room-egress", "http://private.test/"); !errors.Is(err, ErrEgressDenied) {
			t.Fatalf("direct private Open with allowPrivate=false = %v, want ErrEgressDenied", err)
		}
		pubState, err := deniedSvc.Open(ctx, "room-egress", "http://public.test/")
		if err != nil {
			t.Fatalf("open public.test: %v", err)
		}
		waitForContent(t, ctx, deniedSvc, "room-egress", pubState.ID, "Public page")
		_, _ = deniedSvc.Run(ctx, "room-egress", pubState.ID, Command{Action: "navigate", URL: "http://public.test/redirect-private"})
		time.Sleep(250 * time.Millisecond)
		if privateHits.Load() != 0 {
			t.Fatalf("private redirect or subresource bypassed desktop egress policy: %d hits", privateHits.Load())
		}

		// 2) Admin explicitly allows private networks: intranet works, link-local stays blocked.
		t.Setenv(PrivateNetworkEnv, "true")
		allowedSvc := New()
		defer allowedSvc.Close()
		allowedSvc.policy.lookup = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			if host == "intranet.test" {
				return []netip.Addr{netip.MustParseAddr("192.168.42.10")}, nil
			}
			return net.DefaultResolver.LookupNetIP(ctx, network, host)
		}
		allowedSvc.policy.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			if strings.HasPrefix(address, "192.168.42.10:") {
				return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(privateSrv.URL, "http://"))
			}
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}
		if _, err := allowedSvc.Open(ctx, "room-egress-allow", "http://169.254.169.254/"); !errors.Is(err, ErrEgressDenied) {
			t.Fatalf("link-local Open with allowPrivate=true = %v, want ErrEgressDenied", err)
		}
		intraState, err := allowedSvc.Open(ctx, "room-egress-allow", "http://intranet.test/")
		if err != nil {
			t.Fatalf("open intranet.test with allowPrivate=true: %v", err)
		}
		waitForContent(t, ctx, allowedSvc, "room-egress-allow", intraState.ID, "PRIVATE-MARKER")
	})
}

func waitForContent(t *testing.T, ctx context.Context, s *Service, room, id, want string) Snapshot {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		snap, err := s.Snapshot(ctx, room, id)
		if err == nil && strings.Contains(snap.Content, want) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q (last error %v, content:\n%s)", want, err, snap.Content)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

var refLine = regexp.MustCompile(`^\[([^\]]+)\] (\S+) ("(?:\\.|[^"\\])*")`)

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
