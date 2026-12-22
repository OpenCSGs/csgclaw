package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/mcp"
	"csgclaw/internal/opencsgmcp"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDocumentBootstrapCSPHashMatchesSource(t *testing.T) {
	source, err := os.ReadFile("../../web/packages/app/index.html")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?s)<script id="document-bootstrap">(.*?)</script>`).FindSubmatch(source)
	if len(match) != 2 {
		t.Fatal("document bootstrap script is missing")
	}
	digest := sha256.Sum256(match[1])
	expected := "'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
	if documentBootstrapCSPHash != expected {
		t.Fatalf("bootstrap CSP hash = %s, want %s", documentBootstrapCSPHash, expected)
	}
}

func TestDesktopSecurityHeadersAllowOnlyHashedInlineBootstrap(t *testing.T) {
	header := make(http.Header)
	setDesktopSecurityHeaders(header)
	csp := header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' "+documentBootstrapCSPHash) {
		t.Fatalf("Content-Security-Policy = %q, want bootstrap script hash", csp)
	}
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("Content-Security-Policy = %q, unsafe-inline must remain disabled", csp)
	}
	if !strings.Contains(csp, "frame-src 'self' blob: http: https:") {
		t.Fatalf("Content-Security-Policy = %q, want attachment previews and sandboxed browser frames", csp)
	}
	if !strings.Contains(csp, "object-src 'none'") {
		t.Fatalf("Content-Security-Policy = %q, object embedding must remain disabled", csp)
	}
}

func TestDesktopRendererOnlyAllowsSameOriginGuideEmbedding(t *testing.T) {
	handler, err := desktopRendererSecurityHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 59842}, DesktopOptions{
		BaseURL: "http://127.0.0.1:59842", SessionToken: strings.Repeat("s", 43),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/", "/onboarding-guide/guide.html?locale=en", "/onboarding-guide/guide.js", "/api/v1/agents", "/onboarding-guide/other.html"} {
		t.Run(route, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:59842"+route, nil))
			wantAncestor, wantFrame := "frame-ancestors 'none'", "DENY"
			if strings.HasPrefix(route, "/onboarding-guide/guide.html?") {
				wantAncestor, wantFrame = "frame-ancestors 'self'", "SAMEORIGIN"
			}
			csp := rec.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, wantAncestor) || rec.Header().Get("X-Frame-Options") != wantFrame {
				t.Fatalf("unexpected embedding policy: CSP=%q X-Frame-Options=%q", csp, rec.Header().Get("X-Frame-Options"))
			}
			if !strings.Contains(csp, "script-src 'self' "+documentBootstrapCSPHash) || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
				t.Fatalf("script policy must remain restricted: %q", csp)
			}
		})
	}
}

func TestDesktopSecuritySeparatesRendererAndSandboxAuthentication(t *testing.T) {
	const (
		rendererHost = "127.0.0.1:59842"
		sandboxHost  = "host.docker.internal:59843"
		sessionToken = "sssssssssssssssssssssssssssssssssssssssssss"
		serverToken  = "server-access-token"
	)

	opts := DesktopOptions{
		BaseURL:           "http://" + rendererHost,
		SessionToken:      sessionToken,
		ServerAccessToken: serverToken,
		ServerAccessHosts: []string{"127.0.0.1:59843", sandboxHost},
	}
	rendererHandler, err := desktopRendererSecurityHandler(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 59842},
		opts,
	)
	if err != nil {
		t.Fatalf("desktopRendererSecurityHandler() error = %v", err)
	}
	sandboxHandler, err := desktopSandboxSecurityHandler(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		&net.TCPAddr{IP: net.IPv4zero, Port: 59843},
		opts,
	)
	if err != nil {
		t.Fatalf("desktopSandboxSecurityHandler() error = %v", err)
	}

	tests := []struct {
		name          string
		sandbox       bool
		host          string
		path          string
		method        string
		authorization string
		origin        string
		wantStatus    int
	}{
		{
			name:          "sandbox accepts scoped file bridge token for matching route",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/agents/agent-a/mcp-file-bridge/file-parser",
			method:        http.MethodPost,
			authorization: "Bearer " + opencsgmcp.FileBridgeToken(serverToken, "agent-a", "file-parser"),
			wantStatus:    http.StatusNoContent,
		},
		{
			name:          "sandbox rejects scoped file bridge token for another agent",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/agents/agent-b/mcp-file-bridge/file-parser",
			method:        http.MethodPost,
			authorization: "Bearer " + opencsgmcp.FileBridgeToken(serverToken, "agent-a", "file-parser"),
			wantStatus:    http.StatusUnauthorized,
		},
		{
			name:          "sandbox rejects scoped file bridge token for another server",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/agents/agent-a/mcp-file-bridge/other-parser",
			method:        http.MethodPost,
			authorization: "Bearer " + opencsgmcp.FileBridgeToken(serverToken, "agent-a", "file-parser"),
			wantStatus:    http.StatusUnauthorized,
		},
		{
			name:          "sandbox rejects scoped file bridge token for non-post request",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/agents/agent-a/mcp-file-bridge/file-parser",
			authorization: "Bearer " + opencsgmcp.FileBridgeToken(serverToken, "agent-a", "file-parser"),
			wantStatus:    http.StatusUnauthorized,
		},
		{
			name:          "sandbox rejects scoped file bridge token for ordinary API",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/messages",
			method:        http.MethodPost,
			authorization: "Bearer " + opencsgmcp.FileBridgeToken(serverToken, "agent-a", "file-parser"),
			wantStatus:    http.StatusUnauthorized,
		},
		{
			name:       "renderer accepts external loopback browser",
			host:       rendererHost,
			path:       "/api/v1/messages",
			origin:     "http://" + rendererHost,
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "renderer accepts OAuth navigation without credentials",
			host:       rendererHost,
			path:       "/oauth/callback?state=fixture",
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "renderer accepts a site origin for OAuth callbacks",
			host:       rendererHost,
			path:       "/oauth/callback",
			origin:     "https://opencsg-stg.com",
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "renderer rejects an unknown OAuth origin",
			host:       rendererHost,
			path:       "/oauth/callback",
			origin:     "https://opencsg-stg.com.example",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "renderer restricts cross-site OAuth callbacks to GET",
			host:       rendererHost,
			path:       "/oauth/callback",
			method:     http.MethodPost,
			origin:     "https://qa.opencsg.com",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "renderer rejects cross-site requests to other routes",
			host:       rendererHost,
			path:       "/api/v1/auth/status",
			origin:     "https://opencsg.com",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "renderer checks host for OAuth callbacks",
			host:       "attacker.invalid:59842",
			path:       "/oauth/callback",
			origin:     "https://qa.opencsg.com",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "sandbox rejects unauthenticated OAuth callbacks",
			sandbox:    true,
			host:       sandboxHost,
			path:       "/oauth/callback",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "renderer health remains unauthenticated",
			host:       rendererHost,
			path:       "/healthz",
			wantStatus: http.StatusNoContent,
		},
		{
			name:          "renderer accepts session token",
			host:          rendererHost,
			path:          "/api/v1/messages",
			authorization: "Bearer " + sessionToken,
			origin:        "http://" + rendererHost,
			wantStatus:    http.StatusNoContent,
		},
		{
			name:          "sandbox accepts server token without browser origin",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/channels/csgclaw/participants/pt-worker/events",
			authorization: "Bearer " + serverToken,
			wantStatus:    http.StatusNoContent,
		},
		{
			name:          "sandbox rejects renderer session token",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/messages",
			authorization: "Bearer " + sessionToken,
			wantStatus:    http.StatusUnauthorized,
		},
		{
			name:       "sandbox health still requires server token",
			sandbox:    true,
			host:       sandboxHost,
			path:       "/healthz",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:          "sandbox rejects browser origin",
			sandbox:       true,
			host:          sandboxHost,
			path:          "/api/v1/messages",
			authorization: "Bearer " + serverToken,
			origin:        "http://" + sandboxHost,
			wantStatus:    http.StatusForbidden,
		},
		{
			name:          "server token cannot authorize an unknown host",
			sandbox:       true,
			host:          "attacker.invalid:59842",
			path:          "/api/v1/messages",
			authorization: "Bearer " + serverToken,
			wantStatus:    http.StatusBadRequest,
		},
		{
			name:          "renderer still rejects a foreign origin",
			host:          rendererHost,
			path:          "/api/v1/messages",
			authorization: "Bearer " + sessionToken,
			origin:        "https://attacker.invalid",
			wantStatus:    http.StatusForbidden,
		},
		{
			name:          "sandbox listener rejects renderer host",
			sandbox:       true,
			host:          rendererHost,
			path:          "/api/v1/messages",
			authorization: "Bearer " + sessionToken,
			wantStatus:    http.StatusBadRequest,
		},
		{
			name:          "renderer listener rejects sandbox host",
			host:          sandboxHost,
			path:          "/api/v1/messages",
			authorization: "Bearer " + serverToken,
			wantStatus:    http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, "http://"+tt.host+tt.path, nil)
			req.Host = tt.host
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			recorder := httptest.NewRecorder()

			requestHandler := rendererHandler
			if tt.sandbox {
				requestHandler = sandboxHandler
			}
			requestHandler.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %q", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
		})
	}
}

func TestDesktopSecurityRejectsInvalidSandboxHosts(t *testing.T) {
	const sessionToken = "sssssssssssssssssssssssssssssssssssssssssss"
	for _, host := range []string{
		"host.docker.internal:12345",
		"host.docker.internal:59843/path",
		"user@host.docker.internal:59843",
	} {
		t.Run(strings.ReplaceAll(host, "/", "_"), func(t *testing.T) {
			_, err := desktopSandboxSecurityHandler(
				http.NotFoundHandler(),
				&net.TCPAddr{IP: net.IPv4zero, Port: 59843},
				DesktopOptions{
					BaseURL:           "http://127.0.0.1:59842",
					SessionToken:      sessionToken,
					ServerAccessToken: "server-access-token",
					ServerAccessHosts: []string{host},
				},
			)
			if err == nil {
				t.Fatalf("desktopSecurityHandler() error = nil for host %q", host)
			}
		})
	}
}

func TestDesktopSandboxAuthenticatesScopedAgentsWithoutRelaxingOrigin(t *testing.T) {
	calls := 0
	handler, err := desktopSandboxSecurityHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") == "Bearer signed-agent" && r.URL.Path == "/api/v1/admin" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}), &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 18081}, DesktopOptions{
		ServerAccessToken: "admin-token", ServerAccessHosts: []string{"127.0.0.1:18081"},
		ValidateAgentAccessToken: func(token string) bool { return token == "signed-agent" },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, token, host, origin, path string
		status                          int
		downstream                      bool
	}{
		{"scoped Agent", "signed-agent", "127.0.0.1:18081", "", "/api/v1/agents/agent-alice/mcp", 204, true},
		{"administrator", "admin-token", "127.0.0.1:18081", "", "/api/v1/admin", 204, true},
		{"invalid Agent", "forged-agent", "127.0.0.1:18081", "", "/api/v1/agents/agent-alice/mcp", 401, false},
		{"missing credential", "", "127.0.0.1:18081", "", "/api/v1/agents/agent-alice/mcp", 401, false},
		{"foreign origin", "signed-agent", "127.0.0.1:18081", "https://evil.example", "/api/v1/agents/agent-alice/mcp", 403, false},
		{"foreign host", "signed-agent", "evil.example:18081", "", "/api/v1/agents/agent-alice/mcp", 400, false},
		{"downstream scope preserved", "signed-agent", "127.0.0.1:18081", "", "/api/v1/admin", 403, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := calls
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18081"+test.path, nil)
			req.Host = test.host
			if test.token != "" {
				req.Header.Set("Authorization", "Bearer "+test.token)
			}
			if test.origin != "" {
				req.Header.Set("Origin", test.origin)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != test.status || (calls > before) != test.downstream {
				t.Fatalf("status=%d reached downstream=%v", rec.Code, calls > before)
			}
		})
	}
}

func TestDesktopSandboxAcceptsAnthropicAPIKeyAgentTokens(t *testing.T) {
	calls := 0
	handler, err := desktopSandboxSecurityHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNoContent)
	}), &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 18082}, DesktopOptions{
		ServerAccessToken: "admin-token", ServerAccessHosts: []string{"127.0.0.1:18082"},
		ValidateAgentAccessToken: func(token string) bool { return token == "signed-agent" },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, apiKey string
		status       int
		downstream   bool
	}{
		{"scoped Agent x-api-key", "signed-agent", 204, true},
		{"invalid Agent x-api-key", "forged-agent", 401, false},
		{"missing x-api-key", "", 401, false},
		{"administrator token is not an Agent token", "admin-token", 401, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := calls
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18082/api/v1/agents/agent-alice/tasks/room-1/llm/v1/messages", nil)
			req.Host = "127.0.0.1:18082"
			if test.apiKey != "" {
				req.Header.Set("x-api-key", test.apiKey)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != test.status || (calls > before) != test.downstream {
				t.Fatalf("status=%d reached downstream=%v", rec.Code, calls > before)
			}
		})
	}
	t.Run("x-api-key is confined to Messages endpoints", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/agents/agent-alice/llm/v1/chat/completions",
			"/api/v1/agents/agent-alice/llm/responses",
			"/api/v1/admin",
		} {
			before := calls
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18082"+path, nil)
			req.Host = "127.0.0.1:18082"
			req.Header.Set("x-api-key", "signed-agent")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != 401 || calls > before {
				t.Fatalf("%s status=%d reached downstream=%v, want 401 without downstream", path, rec.Code, calls > before)
			}
		}
		for _, path := range []string{
			"/api/v1/agents/agent-alice/llm/messages",
			"/api/v1/agents/agent-alice/llm/v1/messages",
		} {
			before := calls
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18082"+path, nil)
			req.Host = "127.0.0.1:18082"
			req.Header.Set("x-api-key", "signed-agent")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != 204 || calls == before {
				t.Fatalf("%s status=%d reached downstream=%v, want 204 downstream", path, rec.Code, calls > before)
			}
		}
	})
}

func TestDesktopSandboxAcceptsProjectedMarketplaceMCPBindings(t *testing.T) {
	const agentID = "agent-weather"
	const name = "weather"
	listener := httptest.NewUnstartedServer(nil)
	baseURL := "http://" + listener.Listener.Addr().String()
	upstream := mcpsdk.NewServer(&mcpsdk.Implementation{Name: name, Version: "1"}, nil)
	proxy := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return upstream }, nil)
	handler, err := desktopSandboxSecurityHandler(proxy, listener.Listener.Addr(), DesktopOptions{
		ServerAccessHosts: []string{listener.Listener.Addr().String()},
	})
	if err != nil {
		t.Fatal(err)
	}
	listener.Config.Handler = handler
	listener.Start()
	defer listener.Close()

	controller, err := agents.NewController(config.ModelConfig{}, config.ServerConfig{
		ListenAddr: listener.Listener.Addr().String(),
	}, "", filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	bindings := map[string]any{name: map[string]any{
		"url": "https://weather.public.opencsg.com/mcp",
		mcp.ManagedMetaKey: map[string]any{mcp.ManagedMetaNamespace: map[string]any{
			"type": mcp.RemoteHubMCPType, "auth_type": opencsgmcp.CSGHubAuthType, "resource_id": "builtin:weather",
		}},
	}}
	for _, kind := range []string{agents.RuntimeKindCodex, agents.RuntimeKindDSH} {
		t.Run(kind, func(t *testing.T) {
			projected, err := controller.MaterializeRuntimeMCPServers(t.Context(), kind, agentID, bindings)
			if err != nil {
				t.Fatal(err)
			}
			entry := projected[name].(map[string]any)
			token := entry["headers"].(map[string]any)["Authorization"].(string)
			if entry["url"] != mcp.MarketplaceRuntimeProxyURL(baseURL, agentID, name) {
				t.Fatal("runtime MCP binding did not target the desktop listener")
			}
			const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"runtime-test","version":"1"}}}`
			for target, want := range map[string]int{
				entry["url"].(string): http.StatusOK,
				mcp.MarketplaceRuntimeProxyURL(baseURL, "another-agent", name): http.StatusUnauthorized,
			} {
				request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(initialize))
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("Accept", "application/json, text/event-stream")
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Authorization", token)
				response, err := listener.Client().Do(request)
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if response.StatusCode != want {
					t.Fatalf("desktop initialize returned %d, want %d", response.StatusCode, want)
				}
			}
		})
	}
}
