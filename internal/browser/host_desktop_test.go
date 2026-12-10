package browser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeDesktopHost records the CDP commands the Go side sends to the Electron
// host and answers the handful of them these tests exercise.
type fakeDesktopHost struct {
	t       *testing.T
	mu      sync.Mutex
	calls   []recordedCall
	token   string
	results map[string]any
}

type recordedCall struct {
	id     string
	url    string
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
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.calls = append(f.calls, recordedCall{id: body.ID, url: body.URL, method: body.Method, params: body.Params})
		result, ok := f.results[body.Method]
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
	err := client.exec(context.Background(), "view", "", "Runtime.evaluate", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "desktop browser host is unreachable") {
		t.Fatalf("exec() error = %v, want an unreachable-host error", err)
	}
}

func TestDesktopHostClickSendsOneComposedGesture(t *testing.T) {
	fake, client := newFakeDesktopHost(t, map[string]any{
		"DOM.scrollIntoViewIfNeeded": map[string]any{},
		"DOM.getBoxModel": map[string]any{
			"model": map[string]any{"content": []float64{10, 20, 110, 20, 110, 70, 10, 70}},
		},
		"CsgClaw.click": map[string]any{},
	})
	host := newDesktopHost(client, "session-1", "https://example.com/")
	if err := host.Click(context.Background(), 42); err != nil {
		t.Fatalf("Click() error = %v", err)
	}
	calls := fake.recorded()
	if len(calls) != 3 {
		t.Fatalf("calls = %v, want scroll + box model + one composed click", calls)
	}
	for _, call := range calls {
		if call.id != "session-1" {
			t.Fatalf("call %s used view %q, want the session id", call.method, call.id)
		}
		if call.method == "Input.dispatchMouseEvent" {
			t.Fatalf("click must not be split into raw mouse events: %v", calls)
		}
	}
	click := calls[2]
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

func TestDesktopHostKeySendsOneComposedStroke(t *testing.T) {
	fake, client := newFakeDesktopHost(t, map[string]any{"CsgClaw.key": map[string]any{}})
	host := newDesktopHost(client, "session-2", "https://example.com/")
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
	host := newDesktopHost(client, "session-3", "https://example.com/")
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
	host := newDesktopHost(newDesktopClient(), "session-4", "https://example.com/")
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
