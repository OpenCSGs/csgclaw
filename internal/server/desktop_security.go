package server

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"csgclaw/internal/auth"
	"csgclaw/internal/mcp"
	"csgclaw/internal/opencsgmcp"
)

type DesktopOptions struct {
	BaseURL           string
	SessionToken      string
	ServerAccessToken string
	ServerAccessHosts []string
	// ValidateAgentAccessToken authenticates scoped runtime credentials. Route
	// and resource authorization remains with the downstream API middleware.
	ValidateAgentAccessToken func(string) bool
}

// SHA-256 of the exact inline #document-bootstrap script in web/packages/app/index.html.
// Update this value whenever that script's content or whitespace changes.
const documentBootstrapCSPHash = "'sha256-6+LwiuNI3rMs0s+LRNmErC0KIlO7j9xL7m1zp4RZ7hg='"

func desktopRendererSecurityHandler(next http.Handler, listenerAddr net.Addr, opts DesktopOptions) (http.Handler, error) {
	if next == nil {
		return nil, fmt.Errorf("desktop renderer handler is required")
	}
	token := strings.TrimSpace(opts.SessionToken)
	if len(token) < 43 {
		return nil, fmt.Errorf("desktop session token must contain at least 256 bits")
	}

	baseURL, err := url.Parse(strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"))
	if err != nil || baseURL.Scheme != "http" || baseURL.User != nil || baseURL.Path != "" || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, fmt.Errorf("invalid desktop base URL")
	}
	if baseURL.Hostname() != "127.0.0.1" {
		return nil, fmt.Errorf("desktop base URL must use 127.0.0.1")
	}
	if listenerAddr == nil || baseURL.Host != listenerAddr.String() {
		return nil, fmt.Errorf("desktop base URL does not match listener")
	}

	expectedOrigin := baseURL.Scheme + "://" + baseURL.Host
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setDesktopSecurityHeaders(w.Header())
		// Only the bundled guide may be embedded by the same-origin renderer.
		if r.URL.Path == "/onboarding-guide/guide.html" {
			csp := w.Header().Get("Content-Security-Policy")
			w.Header().Set("Content-Security-Policy", strings.Replace(csp, "frame-ancestors 'none'", "frame-ancestors 'self'", 1))
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		}
		requestHost := strings.ToLower(strings.TrimSpace(r.Host))
		origin := strings.TrimSpace(r.Header.Get("Origin"))

		if requestHost != strings.ToLower(baseURL.Host) {
			http.Error(w, "invalid host", http.StatusBadRequest)
			return
		}
		oauthCallback := r.Method == http.MethodGet && r.URL.EscapedPath() == auth.OAuthCallbackPath && auth.IsOAuthOrigin(origin)
		if origin != "" && origin != expectedOrigin && !oauthCallback {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}

// isAgentMessagesPath limits Anthropic-style x-api-key authentication to the
// Messages endpoints bridged for DSH 0.2.x. Every other route must keep using
// the existing Bearer, administrator, or file-bridge credentials.
func isAgentMessagesPath(path string) bool {
	path = strings.TrimSuffix(path, "/")
	return strings.HasSuffix(path, "/llm/messages") || strings.HasSuffix(path, "/llm/v1/messages")
}

func desktopSandboxSecurityHandler(next http.Handler, listenerAddr net.Addr, opts DesktopOptions) (http.Handler, error) {
	if next == nil {
		return nil, fmt.Errorf("desktop sandbox handler is required")
	}
	if listenerAddr == nil {
		return nil, fmt.Errorf("desktop sandbox listener is required")
	}
	_, listenerPort, err := net.SplitHostPort(listenerAddr.String())
	if err != nil || listenerPort == "" {
		return nil, fmt.Errorf("invalid desktop sandbox listener address")
	}
	serverAccessHosts, err := normalizeDesktopServerAccessHosts(opts.ServerAccessHosts, listenerPort)
	if err != nil {
		return nil, err
	}
	expectedServerAuthorization := ""
	if serverToken := strings.TrimSpace(opts.ServerAccessToken); serverToken != "" {
		expectedServerAuthorization = "Bearer " + serverToken
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setDesktopSecurityHeaders(w.Header())
		requestHost := strings.ToLower(strings.TrimSpace(r.Host))
		if _, ok := serverAccessHosts[requestHost]; !ok {
			http.Error(w, "invalid host", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(r.Header.Get("Origin")) != "" {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		got := r.Header.Get("Authorization")
		serverAuthorized := expectedServerAuthorization != "" &&
			subtle.ConstantTimeCompare([]byte(got), []byte(expectedServerAuthorization)) == 1
		bridgeAuthorized := desktopFileBridgeAuthorized(r, got, opts.ServerAccessToken)
		agentAuthorized := false
		if !serverAuthorized && opts.ValidateAgentAccessToken != nil && strings.HasPrefix(got, "Bearer ") {
			agentAuthorized = opts.ValidateAgentAccessToken(strings.TrimPrefix(got, "Bearer "))
		}
		// Anthropic-compatible model clients (DSH 0.2.2+) authenticate with
		// x-api-key instead of an Authorization header. Accept that form when
		// the credential is a valid scoped Agent token, without weakening the
		// existing Bearer paths.
		if !serverAuthorized && !bridgeAuthorized && !agentAuthorized && opts.ValidateAgentAccessToken != nil && isAgentMessagesPath(r.URL.Path) {
			if token := strings.TrimSpace(r.Header.Get("x-api-key")); token != "" {
				agentAuthorized = opts.ValidateAgentAccessToken(token)
			}
		}
		if !serverAuthorized && !bridgeAuthorized && !agentAuthorized && !desktopMarketplaceAuthorized(r, got) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="csgclaw-desktop"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}

func desktopFileBridgeAuthorized(r *http.Request, authorization, serverAccessToken string) bool {
	if r.Method != http.MethodPost || strings.TrimSpace(serverAccessToken) == "" {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 6 || parts[0] != "api" || parts[1] != "v1" || parts[2] != "agents" || parts[4] != "mcp-file-bridge" {
		return false
	}
	agentID := strings.TrimSpace(parts[3])
	serverName := strings.TrimSpace(parts[5])
	if agentID == "" || serverName == "" {
		return false
	}
	token := strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
	return opencsgmcp.ValidFileBridgeToken(token, serverAccessToken, agentID, serverName)
}

func desktopMarketplaceAuthorized(r *http.Request, authorization string) bool {
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodDelete:
	default:
		return false
	}
	token, bearer := strings.CutPrefix(authorization, "Bearer ")
	binding, route := strings.CutPrefix(r.URL.EscapedPath(), mcp.MarketplaceRuntimeProxyPath)
	agentPath, namePath, scoped := strings.Cut(binding, "/")
	if !bearer || !route || !scoped || strings.Contains(namePath, "/") {
		return false
	}
	agentID, agentErr := url.PathUnescape(agentPath)
	name, nameErr := url.PathUnescape(namePath)
	return agentErr == nil && nameErr == nil && mcp.ValidMarketplaceRuntimeProxyToken(agentID, name, token)
}

func normalizeDesktopServerAccessHosts(hosts []string, expectedPort string) (map[string]struct{}, error) {
	normalized := make(map[string]struct{}, len(hosts))
	for _, rawHost := range hosts {
		rawHost = strings.TrimSpace(rawHost)
		if rawHost == "" {
			continue
		}
		parsed, err := url.Parse("http://" + rawHost)
		if err != nil || parsed.User != nil || parsed.Hostname() == "" || parsed.Path != "" ||
			parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Port() != expectedPort {
			return nil, fmt.Errorf("invalid desktop server access host %q", rawHost)
		}
		normalized[strings.ToLower(parsed.Host)] = struct{}{}
	}
	return normalized, nil
}

func setDesktopSecurityHeaders(header http.Header) {
	header.Set("Content-Security-Policy", strings.Join([]string{
		"default-src 'self'",
		"base-uri 'self'",
		"object-src 'none'",
		"frame-ancestors 'none'",
		"script-src 'self' " + documentBootstrapCSPHash,
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob: https:",
		"font-src 'self' data:",
		"connect-src 'self' https: wss:",
		"worker-src 'self' blob:",
		"frame-src 'self' blob: http: https:",
		"form-action 'self' https:",
	}, "; "))
	header.Set("Cross-Origin-Opener-Policy", "same-origin")
	header.Set("Permissions-Policy", "camera=(), microphone=(self), geolocation=(), display-capture=(), usb=(), serial=(), hid=()")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "DENY")
}
