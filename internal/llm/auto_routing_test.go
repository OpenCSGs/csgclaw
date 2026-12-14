package llm

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
)

const (
	testRouterSession = "ses_0123456789abcdef0123456789abcdef"
	testRouterTurn    = "turn_0123456789abcdef0123456789abcdef"
	testNextTurn      = "turn_fedcba9876543210fedcba9876543210"
)

func TestAutoRoutingHeaders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	requests := make(chan http.Header, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Header
		w.Header().Set("CSG-Router-Session-Id", testRouterSession)
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("CSG-Router-Turn-Id", testNextTurn)
		} else {
			w.Header().Set("CSG-Router-Turn-Id", testRouterTurn)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"ok","object":"response","status":"completed","output":[]}`)
	}))
	defer upstream.Close()
	base := upstream.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	service := NewService(config.ModelConfig{}, nil)
	profile := agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: base, APIKey: "fixture", ModelID: "auto:quality"}
	call := service.Responses
	send := func(bot, session, turn, wantSession, wantTurn string) {
		t.Helper()
		ctx := WithTaskProfile(t.Context(), profile)
		if session != "" {
			ctx = WithNativeRequestMetadata(ctx, session, turn)
		}
		resp, err := call(ctx, bot, []byte(`{"input":"hello","messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		h := <-requests
		if s, id := h.Get("CSG-Router-Session-Id"), h.Get("CSG-Router-Turn-Id"); s != wantSession || id != wantTurn {
			t.Errorf("%s/%s/%s: got (%q,%q), want (%q,%q)", bot, session, turn, s, id, wantSession, wantTurn)
		}
		if profile.ModelID == "auto:quality" && h.Get("CSG-Router-Auto-Profile") != "quality" {
			t.Error("missing Auto profile")
		}
	}
	send("alice", "thread", "first", "", "")
	send("alice", "thread", "first", testRouterSession, testRouterTurn)
	call = service.ChatCompletionsStream
	send("alice", "thread", "second", testRouterSession, "")
	send("alice", "thread", "second", testRouterSession, testNextTurn)
	call = service.Responses
	send("alice", "other", "second", "", "")
	send("bob", "thread", "second", "", "")
	send("alice", "", "", "", "")
	send("alice", "", "", "", "")
	profile.APIKey = "different"
	send("alice", "thread", "second", "", "")
	profile.APIKey = "fixture"
	profile.ModelID = "fixed"
	send("alice", "thread", "second", "", "")
	profile.ModelID = "auto"
	send("alice", "thread", "third", testRouterSession, "")
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", "https://other.example/v1")
	send("alice", "thread", "third", "", "")
	send("alice", "thread", "third", "", "")
}

func TestAutoRoutingRetryAndInvalidHeaders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		session, turn := r.Header.Get("CSG-Router-Session-Id"), r.Header.Get("CSG-Router-Turn-Id")
		if n == 1 {
			if session != "" || turn != "" {
				t.Error("first attempt sent stale IDs")
			}
			w.Header().Set("CSG-Router-Session-Id", testRouterSession)
			w.Header().Set("CSG-Router-Turn-Id", testRouterTurn)
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":{"message":"TLS handshake timeout"}}`)
			return
		}
		if session != testRouterSession || turn != testRouterTurn {
			t.Errorf("attempt %d: got (%q,%q)", n, session, turn)
		}
		w.Header().Set("CSG-Router-Session-Id", "ses_invalid")
		w.Header().Set("CSG-Router-Turn-Id", testNextTurn)
		io.WriteString(w, "{}")
	}))
	defer upstream.Close()
	base := upstream.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	profile := agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: base, ModelID: "auto", APIKey: "fixture",
		Headers: map[string]string{"csg-router-session-id": "stale", "csg-router-turn-id": "stale"}}
	service := NewService(config.ModelConfig{}, protocolProfile{profile})
	ctx := WithNativeRequestMetadata(t.Context(), "s", "t")
	for range 2 {
		resp, err := service.ChatCompletionsStream(ctx, "alice", []byte(`{"messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if calls.Load() != 3 {
		t.Fatalf("got %d attempts", calls.Load())
	}
}

func TestAutoRoutingLateResponseAndEviction(t *testing.T) {
	var routes autoRoutes
	bind := func(session, turn string) *autoTurn {
		ctx := WithNativeRequestMetadata(t.Context(), session, turn)
		return routes.bind(httptest.NewRequestWithContext(ctx, "POST", "https://gateway.example/v1/responses", nil))
	}
	headers := make(http.Header)
	headers.Set(routerSessionHeader, testRouterSession)
	headers.Set(routerTurnHeader, testRouterTurn)
	first := bind("main", "first")
	first.observe(headers)
	second := bind("main", "second")
	headers.Set(routerTurnHeader, testNextTurn)
	second.observe(headers)
	headers.Set(routerTurnHeader, testRouterTurn)
	first.observe(headers)
	bind("main", "second").apply(headers)
	if headers.Get(routerTurnHeader) != testNextTurn {
		t.Error("late response overwrote the active turn")
	}
	for i := range maxAutoSessions {
		bind(fmt.Sprint(i), "first")
	}
	bind("main", "second").apply(headers)
	if len(routes.sessions) > maxAutoSessions || headers.Get(routerSessionHeader) != "" {
		t.Error("oldest Auto session not evicted")
	}
}

func TestAutoRoutingConcurrentThreads(t *testing.T) {
	var routes autoRoutes
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			ctx := WithNativeRequestMetadata(t.Context(), fmt.Sprint(i), "turn")
			req := httptest.NewRequestWithContext(ctx, "POST", "https://gateway.example/v1/responses", nil)
			session := fmt.Sprintf("ses_%032x", i)
			h := make(http.Header)
			h.Set(routerSessionHeader, session)
			h.Set(routerTurnHeader, testRouterTurn)
			routes.bind(req).observe(h)
			routes.bind(req).apply(req.Header)
			if req.Header.Get(routerSessionHeader) != session {
				t.Error("mixed concurrent Auto sessions")
			}
		})
	}
	wg.Wait()
}
