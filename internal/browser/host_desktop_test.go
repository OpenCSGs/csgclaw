package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDesktopHost records the CDP commands the Go side sends to the Electron
// host and answers the handful of them these tests exercise.
type fakeDesktopHost struct {
	t       *testing.T
	mu      sync.Mutex
	calls   []recordedCall
	token   string
	results map[string]any
	handler func(call recordedCall) (any, bool)
}

type recordedCall struct {
	path   string
	id     string
	url    string
	proxy  string
	method string
	params map[string]any
}

func (f *fakeDesktopHost) start() *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+f.token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		var body struct {
			ID     string         `json:"id"`
			URL    string         `json:"url"`
			Proxy  string         `json:"proxy"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := recordedCall{
			path:   r.URL.Path,
			id:     body.ID,
			url:    body.URL,
			proxy:  body.Proxy,
			method: body.Method,
			params: body.Params,
		}
		f.mu.Lock()
		f.calls = append(f.calls, call)
		if r.URL.Path != "/v1/exec" {
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		var (
			result any
			ok     bool
		)
		if f.handler != nil {
			result, ok = f.handler(call)
		}
		if !ok {
			result, ok = f.results[body.Method]
		}
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"unexpected method ` + body.Method + `"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": result})
	}))
	f.t.Cleanup(server.Close)
	return server
}

func (f *fakeDesktopHost) recorded() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

func newFakeDesktopHost(t *testing.T, results map[string]any) (*fakeDesktopHost, *desktopClient) {
	t.Helper()
	fake := &fakeDesktopHost{t: t, token: strings.Repeat("a", 64), results: results}
	server := fake.start()
	t.Setenv(desktopRPCEnv, server.URL)
	t.Setenv(desktopTokenEnv, fake.token)
	client := newDesktopClient()
	if client == nil {
		t.Fatal("newDesktopClient() = nil, want a client for the configured host")
	}
	return fake, client
}

func TestNewDesktopClientRequiresBothEnvironmentValues(t *testing.T) {
	t.Setenv(desktopRPCEnv, "")
	t.Setenv(desktopTokenEnv, "")
	if client := newDesktopClient(); client != nil {
		t.Fatalf("newDesktopClient() = %#v, want nil without a desktop host", client)
	}
}

func TestDesktopClientReportsHostErrorMessage(t *testing.T) {
	t.Setenv(desktopRPCEnv, "http://127.0.0.1:1")
	t.Setenv(desktopTokenEnv, "token")
	client := newDesktopClient()
	err := client.exec(context.Background(), "view", "", "", "Runtime.evaluate", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "desktop browser host is unreachable") {
		t.Fatalf("exec() error = %v, want an unreachable-host error", err)
	}
}

func TestDesktopHostClickSendsOneComposedGesture(t *testing.T) {
	fake, client := newFakeDesktopHost(t, map[string]any{
		"Page.getLayoutMetrics": map[string]any{
			"cssLayoutViewport": map[string]any{"clientWidth": 1280, "clientHeight": 800},
		},
		"DOM.scrollIntoViewIfNeeded": map[string]any{},
		"DOM.getBoxModel": map[string]any{
			"model": map[string]any{"content": []float64{10, 20, 110, 20, 110, 70, 10, 70}},
		},
		"CsgClaw.click": map[string]any{},
	})
	host := newDesktopHost(client, "session-1", "http://127.0.0.1:41001")
	if err := host.Click(context.Background(), 42); err != nil {
		t.Fatalf("Click() error = %v", err)
	}
	calls := fake.recorded()
	if len(calls) != 4 {
		t.Fatalf("calls = %v, want layout metrics + scroll + box model + one composed click", calls)
	}
	for _, call := range calls {
		if call.id != "session-1" {
			t.Fatalf("call %s used view %q, want the session id", call.method, call.id)
		}
		if call.proxy != "http://127.0.0.1:41001" {
			t.Fatalf("call %s proxy = %q, want loopback proxy", call.method, call.proxy)
		}
		if call.method == "Input.dispatchMouseEvent" {
			t.Fatalf("click must not be split into raw mouse events: %v", calls)
		}
	}
	click := calls[3]
	if click.method != "CsgClaw.click" {
		t.Fatalf("last call = %s, want CsgClaw.click", click.method)
	}
	if x, _ := click.params["x"].(float64); x != 60 {
		t.Fatalf("click x = %v, want the box centre 60", click.params["x"])
	}
	if y, _ := click.params["y"].(float64); y != 45 {
		t.Fatalf("click y = %v, want the box centre 45", click.params["y"])
	}
}

func TestDesktopHostClickRejectsUnlaidOutOrOffViewportTarget(t *testing.T) {
	cases := []struct {
		name    string
		width   int
		height  int
		content []float64
		wantErr string
	}{
		{
			name:    "zero viewport",
			width:   0,
			height:  0,
			content: []float64{-20, -10, 0, -10, 0, 10, -20, 10},
			wantErr: "viewport is not ready",
		},
		{
			name:    "negative center coordinates",
			width:   1280,
			height:  800,
			content: []float64{-40, -20, -10, -20, -10, -5, -40, -5},
			wantErr: "outside the clickable viewport",
		},
		{
			name:    "zero area box",
			width:   1280,
			height:  800,
			content: []float64{10, 10, 10, 10, 10, 10, 10, 10},
			wantErr: "no clickable area",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, client := newFakeDesktopHost(t, map[string]any{
				"Page.getLayoutMetrics": map[string]any{
					"cssLayoutViewport": map[string]any{"clientWidth": tc.width, "clientHeight": tc.height},
				},
				"DOM.scrollIntoViewIfNeeded": map[string]any{},
				"DOM.getBoxModel": map[string]any{
					"model": map[string]any{"content": tc.content},
				},
				"CsgClaw.click": map[string]any{},
			})
			host := newDesktopHost(client, "session-click-guard", "")
			err := host.Click(context.Background(), 7)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Click() error = %v, want %q", err, tc.wantErr)
			}
			for _, call := range fake.recorded() {
				if call.method == "CsgClaw.click" {
					t.Fatalf("unexpected CsgClaw.click dispatched for invalid target: %v", call)
				}
			}
		})
	}
}

func TestDesktopHostNavigateWaitsForTargetLoaderAndHandlesSameDocAndRedirects(t *testing.T) {
	t.Run("cross-document navigation resolves once frame commits target loaderId", func(t *testing.T) {
		fake, client := newFakeDesktopHost(t, nil)
		framePolls := 0
		fake.handler = func(call recordedCall) (any, bool) {
			switch call.method {
			case "Page.getFrameTree":
				framePolls++
				loader := "loader-old"
				if framePolls >= 3 {
					loader = "loader-new"
				}
				return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"loaderId": loader}}}, true
			case "Page.navigate":
				return map[string]any{"loaderId": "loader-new"}, true
			case "Runtime.evaluate":
				return map[string]any{"result": map[string]any{"value": "complete"}}, true
			}
			return nil, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		host := newDesktopHost(client, "nav-cross", "")
		if err := host.Navigate(ctx, "https://example.test/dest"); err != nil {
			t.Fatalf("Navigate() error = %v", err)
		}
		if framePolls < 3 {
			t.Fatalf("expected Navigate to poll until loader-new committed, got %d polls", framePolls)
		}
	})

	t.Run("same-document navigation returns immediately when Page.navigate omits loaderId", func(t *testing.T) {
		fake, client := newFakeDesktopHost(t, nil)
		framePolls := 0
		fake.handler = func(call recordedCall) (any, bool) {
			switch call.method {
			case "Page.getFrameTree":
				framePolls++
				return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"loaderId": "loader-same"}}}, true
			case "Page.navigate":
				return map[string]any{}, true
			case "Runtime.evaluate":
				return map[string]any{"result": map[string]any{"value": "complete"}}, true
			}
			return nil, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		host := newDesktopHost(client, "nav-same", "")
		if err := host.Navigate(ctx, "https://example.test/dest#sec"); err != nil {
			t.Fatalf("Navigate() error = %v", err)
		}
		if framePolls != 1 {
			t.Fatalf("same-document Navigate polled frame tree %d times, want 1", framePolls)
		}
	})

	t.Run("cross-document HistoryNavigate waits for loaderId transition", func(t *testing.T) {
		fake, client := newFakeDesktopHost(t, nil)
		framePolls := 0
		fake.handler = func(call recordedCall) (any, bool) {
			switch call.method {
			case "Page.getNavigationHistory":
				return map[string]any{
					"currentIndex": 1,
					"entries": []map[string]any{
						{"id": 1, "url": "https://example.test/start"},
						{"id": 2, "url": "https://example.test/dest"},
					},
				}, true
			case "Page.getFrameTree":
				framePolls++
				loader := "loader-dest"
				if framePolls >= 3 {
					loader = "loader-start"
				}
				return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"loaderId": loader}}}, true
			case "Page.navigateToHistoryEntry":
				return map[string]any{}, true
			case "Runtime.evaluate":
				return map[string]any{"result": map[string]any{"value": "complete"}}, true
			}
			return nil, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		host := newDesktopHost(client, "nav-hist", "")
		if err := host.HistoryNavigate(ctx, -1); err != nil {
			t.Fatalf("HistoryNavigate() error = %v", err)
		}
		if framePolls < 3 {
			t.Fatalf("expected HistoryNavigate to wait for loader change, got %d polls", framePolls)
		}
	})

	t.Run("same-document SPA pushState HistoryNavigate resolves without loaderId change", func(t *testing.T) {
		fake, client := newFakeDesktopHost(t, nil)
		currentIndex := 1
		currentURL := "https://example.test/spa/b"
		fake.handler = func(call recordedCall) (any, bool) {
			switch call.method {
			case "Page.getNavigationHistory":
				return map[string]any{
					"currentIndex": currentIndex,
					"entries": []map[string]any{
						{"id": 10, "url": "https://example.test/spa/a"},
						{"id": 11, "url": "https://example.test/spa/b"},
					},
				}, true
			case "Page.getFrameTree":
				return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"loaderId": "loader-spa"}}}, true
			case "Page.navigateToHistoryEntry":
				currentIndex = 0
				currentURL = "https://example.test/spa/a"
				return map[string]any{}, true
			case "Runtime.evaluate":
				expr, _ := call.params["expression"].(string)
				if expr == "document.readyState" {
					return map[string]any{"result": map[string]any{"value": "complete"}}, true
				}
				return map[string]any{"result": map[string]any{"value": map[string]any{"url": currentURL, "title": "SPA"}}}, true
			}
			return nil, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		host := newDesktopHost(client, "nav-spa", "")
		if err := host.HistoryNavigate(ctx, -1); err != nil {
			t.Fatalf("SPA HistoryNavigate() error = %v", err)
		}
	})

	t.Run("HistoryNavigate refuses to step back onto synthetic about:blank", func(t *testing.T) {
		fake, client := newFakeDesktopHost(t, nil)
		fake.handler = func(call recordedCall) (any, bool) {
			if call.method == "Page.getNavigationHistory" {
				return map[string]any{
					"currentIndex": 1,
					"entries": []map[string]any{
						{"id": 1, "url": "about:blank"},
						{"id": 2, "url": "https://example.test/first"},
					},
				}, true
			}
			return nil, false
		}
		host := newDesktopHost(client, "nav-blank-guard", "")
		if err := host.HistoryNavigate(context.Background(), -1); err != nil {
			t.Fatalf("HistoryNavigate(-1) error = %v", err)
		}
		for _, call := range fake.recorded() {
			if call.method == "Page.navigateToHistoryEntry" {
				t.Fatalf("must not navigate back to synthetic about:blank: %v", call)
			}
		}
	})
}

func TestDesktopServiceEnforcesEgressPolicyAndPassesLoopbackProxy(t *testing.T) {
	fake, _ := newFakeDesktopHost(t, nil)
	loader := "loader-0"
	currentURL := "about:blank"
	fake.handler = func(call recordedCall) (any, bool) {
		switch call.method {
		case "Page.getFrameTree":
			return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"loaderId": loader}}}, true
		case "Page.navigate":
			loader = "loader-1"
			if u, ok := call.params["url"].(string); ok {
				currentURL = u
			}
			return map[string]any{"loaderId": loader}, true
		case "Runtime.evaluate":
			expr, _ := call.params["expression"].(string)
			if expr == "document.readyState" {
				return map[string]any{"result": map[string]any{"value": "complete"}}, true
			}
			return map[string]any{"result": map[string]any{"value": map[string]any{"url": currentURL, "title": "OK"}}}, true
		case "Page.getNavigationHistory":
			return map[string]any{"currentIndex": 0, "entries": []map[string]any{{"id": 1, "url": currentURL}}}, true
		case "Page.getLayoutMetrics":
			return map[string]any{"cssLayoutViewport": map[string]any{"clientWidth": 1280, "clientHeight": 800}}, true
		}
		return nil, false
	}

	// Private network disabled: private IPs are blocked on both Open and navigate.
	t.Setenv(PrivateNetworkEnv, "false")
	svc := New()
	defer svc.Close()

	if _, err := svc.Open(context.Background(), "room-egress", "http://10.0.0.1/"); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("Open private IP with allowPrivate=false = %v, want ErrEgressDenied", err)
	}
	if _, err := svc.Open(context.Background(), "room-egress", "http://169.254.169.254/latest/meta-data"); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("Open link-local IP = %v, want ErrEgressDenied", err)
	}
	if len(fake.recorded()) != 0 {
		t.Fatalf("denied URLs must not reach desktop host: %v", fake.recorded())
	}

	state, err := svc.Open(context.Background(), "room-egress", "http://127.0.0.1:8080/start")
	if err != nil {
		t.Fatalf("Open loopback URL error = %v", err)
	}
	if state.Host != "desktop" {
		t.Fatalf("host = %q, want desktop", state.Host)
	}
	sawProxy := false
	for _, call := range fake.recorded() {
		if call.path == "/v1/exec" {
			if !strings.HasPrefix(call.proxy, "http://127.0.0.1:") {
				t.Fatalf("desktop exec missing loopback proxy URL: %+v", call)
			}
			sawProxy = true
		}
	}
	if !sawProxy {
		t.Fatal("expected at least one /v1/exec call carrying the egress proxy URL")
	}

	if _, err := svc.Run(context.Background(), "room-egress", state.ID, Command{Action: "navigate", URL: "http://192.168.1.10/"}); !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("navigate to private IP with allowPrivate=false = %v, want ErrEgressDenied", err)
	}
}

func TestDesktopServiceEnforcesControlLeaseForUserNavigation(t *testing.T) {
	fake, _ := newFakeDesktopHost(t, nil)
	loader := "loader-init"
	navSeq := 0
	currentURL := "http://127.0.0.1:8080/start"
	fake.handler = func(call recordedCall) (any, bool) {
		switch call.method {
		case "Page.getFrameTree":
			return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"loaderId": loader}}}, true
		case "Page.navigate":
			navSeq++
			loader = "loader-" + strings.Repeat("x", navSeq)
			if u, ok := call.params["url"].(string); ok {
				currentURL = u
			}
			return map[string]any{"loaderId": loader}, true
		case "Page.reload":
			navSeq++
			loader = "loader-" + strings.Repeat("r", navSeq)
			return map[string]any{}, true
		case "Page.navigateToHistoryEntry":
			navSeq++
			loader = "loader-" + strings.Repeat("h", navSeq)
			return map[string]any{}, true
		case "Runtime.evaluate":
			expr, _ := call.params["expression"].(string)
			if expr == "document.readyState" {
				return map[string]any{"result": map[string]any{"value": "complete"}}, true
			}
			return map[string]any{"result": map[string]any{"value": map[string]any{"url": currentURL, "title": "OK"}}}, true
		case "Page.getNavigationHistory":
			return map[string]any{
				"currentIndex": 1,
				"entries": []map[string]any{
					{"id": 1, "url": "http://127.0.0.1:8080/start"},
					{"id": 2, "url": currentURL},
				},
			}, true
		case "Page.getLayoutMetrics":
			return map[string]any{"cssLayoutViewport": map[string]any{"clientWidth": 1280, "clientHeight": 800}}, true
		}
		return nil, false
	}

	svc := New()
	defer svc.Close()
	ctx := context.Background()
	state, err := svc.Open(ctx, "room-ctrl", "http://127.0.0.1:8080/start")
	if err != nil {
		t.Fatalf("Open error = %v", err)
	}

	// While Agent controls the page, user navigation without a lease is rejected.
	for _, cmd := range []Command{
		{Action: "reload"},
		{Action: "back"},
		{Action: "navigate", URL: "http://127.0.0.1:8080/hijack"},
	} {
		if _, err := svc.RunUser(ctx, "room-ctrl", state.ID, cmd, ""); !errors.Is(err, ErrControlRequired) {
			t.Fatalf("RunUser(%s) without lease = %v, want ErrControlRequired", cmd.Action, err)
		}
	}

	control, err := svc.TakeControl(ctx, "room-ctrl", state.ID)
	if err != nil {
		t.Fatalf("TakeControl error = %v", err)
	}
	// Another user without the lease token is also rejected.
	if _, err := svc.RunUser(ctx, "room-ctrl", state.ID, Command{Action: "reload"}, "other-user-token"); !errors.Is(err, ErrControlRequired) {
		t.Fatalf("RunUser(reload) with wrong token = %v, want ErrControlRequired", err)
	}
	// The lease holder can navigate, reload and go back on a desktop session without polling frames.
	if _, err := svc.RunUser(ctx, "room-ctrl", state.ID, Command{Action: "navigate", URL: "http://127.0.0.1:8080/next"}, control.Token); err != nil {
		t.Fatalf("RunUser(navigate) with valid lease error = %v", err)
	}
	if _, err := svc.RunUser(ctx, "room-ctrl", state.ID, Command{Action: "reload"}, control.Token); err != nil {
		t.Fatalf("RunUser(reload) with valid lease error = %v", err)
	}
	if _, err := svc.RunUser(ctx, "room-ctrl", state.ID, Command{Action: "back"}, control.Token); err != nil {
		t.Fatalf("RunUser(back) with valid lease error = %v", err)
	}
}

func TestDesktopHostKeySendsOneComposedStroke(t *testing.T) {
	fake, client := newFakeDesktopHost(t, map[string]any{"CsgClaw.key": map[string]any{}})
	host := newDesktopHost(client, "session-2", "")
	if err := host.Key(context.Background(), "Enter"); err != nil {
		t.Fatalf("Key() error = %v", err)
	}
	calls := fake.recorded()
	if len(calls) != 1 || calls[0].method != "CsgClaw.key" {
		t.Fatalf("calls = %v, want a single CsgClaw.key", calls)
	}
	if calls[0].params["key"] != "Enter" || calls[0].params["code"] != "Enter" {
		t.Fatalf("params = %v, want the Enter key descriptor", calls[0].params)
	}
	if _, ok := calls[0].params["type"]; ok {
		t.Fatalf("params = %v must not carry the CDP event type; the desktop side adds it", calls[0].params)
	}
}

func TestDesktopHostKeyRejectsUnknownKey(t *testing.T) {
	_, client := newFakeDesktopHost(t, map[string]any{})
	host := newDesktopHost(client, "session-3", "")
	if err := host.Key(context.Background(), "F13"); err != errUnsupportedKey {
		t.Fatalf("Key(F13) error = %v, want errUnsupportedKey", err)
	}
}

func TestDesktopHostLockAndCloseUseControlEndpoints(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	t.Cleanup(server.Close)
	t.Setenv(desktopRPCEnv, server.URL)
	t.Setenv(desktopTokenEnv, "token")
	host := newDesktopHost(newDesktopClient(), "session-4", "")
	if err := host.SetInputLock(context.Background(), true); err != nil {
		t.Fatalf("SetInputLock() error = %v", err)
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if len(seen) != 2 || seen[0] != "/v1/lock" || seen[1] != "/v1/close" {
		t.Fatalf("endpoints = %v, want /v1/lock then /v1/close", seen)
	}
}
