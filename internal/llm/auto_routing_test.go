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
	bind := func(session, turn string) (*http.Request, *autoRoute) {
		req := routeRequest(t.Context(), session, turn, "gateway", "fixture")
		return req, routes.bind(req, &modelExchange{auto: true})
	}
	headers := make(http.Header)
	headers.Set(routerSessionHeader, testRouterSession)
	headers.Set(routerTurnHeader, testRouterTurn)
	_, first := bind("main", "first")
	routes.learn(t.Context(), first, headers)
	_, second := bind("main", "second")
	headers.Set(routerTurnHeader, testNextTurn)
	routes.learn(t.Context(), second, headers)
	headers.Set(routerTurnHeader, testRouterTurn)
	routes.learn(t.Context(), first, headers)
	req, _ := bind("main", "second")
	if req.Header.Get(routerTurnHeader) != testNextTurn {
		t.Error("late response overwrote the active turn")
	}
	for i := range maxRoutes {
		bind(fmt.Sprint(i), "first")
	}
	req, _ = bind("main", "second")
	if len(routes.entries) > maxRoutes || req.Header.Get(routerSessionHeader) != "" {
		t.Error("oldest Auto session not evicted")
	}
}

func TestAutoRoutingConcurrentThreads(t *testing.T) {
	var routes autoRoutes
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			req := routeRequest(t.Context(), fmt.Sprint(i), "turn", "gateway", "fixture")
			session := fmt.Sprintf("ses_%032x", i)
			h := make(http.Header)
			h.Set(routerSessionHeader, session)
			h.Set(routerTurnHeader, testRouterTurn)
			routes.learn(req.Context(), routes.bind(req, &modelExchange{auto: true}), h)
			routes.bind(req, &modelExchange{auto: true})
			if req.Header.Get(routerSessionHeader) != session {
				t.Error("mixed concurrent Auto sessions")
			}
		})
	}
	wg.Wait()
}

func TestAutoRoutingRetryWithoutNativeIDs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		session, turn := r.Header.Get(routerSessionHeader), r.Header.Get(routerTurnHeader)
		if n == 2 {
			if session != testRouterSession || turn != testRouterTurn {
				t.Errorf("retry lost its routing IDs: %q %q", session, turn)
			}
		} else if session != "" || turn != "" {
			t.Error("unrelated exchange inherited routing IDs")
		}
		w.Header().Set(routerSessionHeader, testRouterSession)
		w.Header().Set(routerTurnHeader, testRouterTurn)
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":{"message":"TLS handshake timeout"}}`)
			return
		}
		io.WriteString(w, "{}")
	}))
	defer upstream.Close()
	base := upstream.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	profile := agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: base, ModelID: "auto", APIKey: "fixture"}
	service := NewService(config.ModelConfig{}, protocolProfile{profile})
	for range 2 {
		resp, err := service.ChatCompletionsStream(t.Context(), "alice", []byte(`{"messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	if calls.Load() != 3 {
		t.Fatalf("got %d attempts", calls.Load())
	}
}

func TestAutoRoutingRedirectEndpoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, location string
		sameGateway    bool
	}{
		{"bare gateway base", "/v1", false},
		{"different base path", "/other/responses", false},
		{"different query", "/v1/responses?tenant=other", false},
		{"same gateway chat endpoint", "/v1/chat/completions", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const otherSession = "ses_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			var requests atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s, id := r.Header.Get(routerSessionHeader), r.Header.Get(routerTurnHeader)
				switch n := requests.Add(1); n {
				case 1:
					w.Header().Set(routerSessionHeader, testRouterSession)
					w.Header().Set(routerTurnHeader, testRouterTurn)
				case 2:
					if s != testRouterSession || id != testRouterTurn {
						t.Error("missing IDs before redirect")
					}
					http.Redirect(w, r, tc.location, http.StatusTemporaryRedirect)
					return
				case 3:
					if r.URL.RequestURI() != tc.location {
						t.Errorf("unexpected redirect target %s", r.URL.RequestURI())
					}
					if tc.sameGateway {
						if s != testRouterSession || id != testRouterTurn {
							t.Error("lost IDs on same-gateway redirect")
						}
					} else if s != "" || id != "" {
						t.Error("forwarded IDs to a different gateway")
					}
					w.Header().Set(routerSessionHeader, otherSession)
					w.Header().Set(routerTurnHeader, testNextTurn)
				case 4:
					wantSession, wantTurn := testRouterSession, testRouterTurn
					if tc.sameGateway {
						wantSession, wantTurn = otherSession, testNextTurn
					}
					if s != wantSession || id != wantTurn {
						t.Error("wrong cached route after redirect")
					}
				default:
					t.Errorf("unexpected request %d", n)
				}
				io.WriteString(w, "{}")
			}))
			defer gateway.Close()
			base := gateway.URL + "/v1"
			t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
			service := NewService(config.ModelConfig{}, protocolProfile{agent.AgentProfile{
				Provider: agent.ProviderAPI, BaseURL: base, ModelID: "auto", APIKey: "fixture",
			}})
			ctx := WithNativeRequestMetadata(t.Context(), "thread", "turn")
			for range 3 {
				resp, err := service.Responses(ctx, "alice", []byte(`{"input":"hello"}`))
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
			}
			if requests.Load() != 4 {
				t.Fatalf("got %d requests, want 4", requests.Load())
			}
		})
	}
}
