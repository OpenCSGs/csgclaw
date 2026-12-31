package api

import (
	"context"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/relay"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const authCallbackPath = auth.SSOCallbackPath

type authLoginRequest struct {
	discoveryClient  *http.Client
	ReturnURL        string `json:"return_url,omitempty"`
	OpenCSGBaseURL   string `json:"opencsg_base_url,omitempty"`
	CSGHubBaseURL    string `json:"csghub_base_url,omitempty"`
	AIGatewayBaseURL string `json:"ai_gateway_base_url,omitempty"`
	CallbackURL      string `json:"-"`
	ScionState       string `json:"-"`
	AdvertiseBaseURL string `json:"-"`
}

var appAuthStatus = func(r *http.Request) (auth.Status, error) {
	return auth.Default().Status(r.Context())
}

var appAuthLogin = func(r *http.Request, req authLoginRequest) (auth.LoginResponse, error) {
	svc := *auth.Default()
	if req.discoveryClient != nil {
		svc.HTTPClient = req.discoveryClient
	}
	return svc.Login(r.Context(), auth.LoginOptions{
		ReturnURL:        req.ReturnURL,
		ScionState:       req.ScionState,
		CallbackURL:      req.CallbackURL,
		AdvertiseBaseURL: req.AdvertiseBaseURL,
		OpenCSGBaseURL:   req.OpenCSGBaseURL,
		CSGHubBaseURL:    req.CSGHubBaseURL,
		AIGatewayBaseURL: req.AIGatewayBaseURL,
	})
}

func (h *Handler) accountService() *auth.Service {
	svc := *auth.Default()
	if h.workspace != nil || h.relayManager != nil {
		svc.ChangeAccount = func(ctx context.Context, next auth.Account, commit func() error) error {
			change := commit
			if h.relayManager != nil {
				change = func() error {
					ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
					defer cancel()
					return h.relayManager.ChangeAccount(ctx, next.BaseURL, next.UserUUID, commit)
				}
			}
			if h.workspace != nil {
				return h.workspace.ChangeAccount(ctx, next, change)
			}
			return change()
		}
	}
	return &svc
}

var appAuthLogout = func(svc *auth.Service, r *http.Request) (auth.Status, error) {
	return svc.Logout(r.Context())
}

var appAuthCallback = func(svc *auth.Service, r *http.Request, advertiseBaseURL string) (string, error) {
	values := r.URL.Query()
	if !auth.IsOAuthCallback(values) && values.Get("jwt_token") == "" {
		if token := bearerToken(r.Header.Get("Authorization")); token != "" {
			values = cloneURLValues(values)
			values.Set("jwt_token", token)
		}
	}
	return svc.CompleteCallback(r.Context(), values, auth.CallbackOptions{
		AdvertiseBaseURL: advertiseBaseURL,
	})
}

func (h *Handler) withSessionExpiry(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithSessionExpiry(r.Context(), func(ctx context.Context, account auth.Account, commit func() error) error {
			change := h.accountService().ChangeAccount
			var err error
			if change != nil {
				err = change(ctx, account, commit)
			} else {
				err = commit()
			}
			if err == nil {
				h.afterSignOut(r.WithContext(ctx))
			}
			return err
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *Handler) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	status, err := appAuthStatus(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.syncAgentHubService(r)
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setNoStoreHeaders(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	values := r.URL.Query()
	if (r.URL.Path == auth.OAuthCallbackPath) != auth.IsOAuthCallback(values) {
		http.Error(w, "Invalid callback", http.StatusBadRequest)
		return
	}
	if r.URL.Path == auth.OAuthCallbackPath && len(values["state"]) == 1 {
		state := values.Get("state")
		h.scionLoginMu.Lock()
		_, scion := h.scionLogins[state]
		h.scionLoginMu.Unlock()
		if scion {
			h.handleScionLoginCallback(w, r, state)
			return
		}
		if fixed, err := auth.SandboxOAuthCallbackURL(); err == nil && fixed != "" {
			if h.apps != nil && h.apps.MatchesSandboxOAuthState(state, fixed) {
				h.handleAppResourceOAuthCallback(w, r)
				return
			}
			if svc, err := h.connectorService(); err == nil && svc != nil && svc.MatchesSandboxOAuthState(state, fixed) {
				h.handleGitHubConnectorOAuthCallback(w, r)
				return
			}
		}
	}
	if state := auth.CallbackScionState(values); state != "" && !auth.IsOAuthCallback(values) {
		h.handleScionLoginCallback(w, r, state)
		return
	}
	advertiseBaseURL := h.authAdvertiseBaseURL()
	redirectURL, err := appAuthCallback(h.accountService(), r, advertiseBaseURL)
	if err != nil {
		status := http.StatusBadRequest
		reason := "invalid_callback"
		if !auth.IsCallbackValidationError(err) {
			status = http.StatusBadGateway
			reason = "account_sync_failed"
		}
		if errors.Is(err, driveworkspace.ErrUnmount) {
			status, reason = http.StatusConflict, "drive_unmount_failed"
		}
		if errors.Is(err, relay.ErrDisconnectForAccountChange) {
			status, reason = http.StatusBadGateway, "relay_disconnect_before_account_change_failed"
			slog.Warn("disconnect AgenticHub before OpenCSG login change failed", "error", err)
		}
		if redirectURL == "" && !auth.IsOAuthCallback(values) {
			redirectURL = auth.CallbackReturnURL(values, advertiseBaseURL)
		}
		if redirectURL != "" {
			http.Redirect(w, r, authCallbackResultRedirectURL(redirectURL, "failed", reason), http.StatusFound)
			return
		}
		if errors.Is(err, driveworkspace.ErrUnmount) {
			writeAgentOperationError(w, err, status)
			return
		}
		if errors.Is(err, relay.ErrDisconnectForAccountChange) {
			writeCodedAPIError(w, status, reason, "Could not disconnect AgenticHub channels. Please retry.")
			return
		}
		http.Error(w, "OpenCSG sign-in failed", status)
		return
	}
	if err := h.refreshOpenCSGModelProvider(r.Context()); err != nil {
		slog.Warn("refresh OpenCSG models after login failed", "error", err)
	}
	h.syncAgentHubService(r)
	h.resetEnvironmentSensitiveRuntimes()
	h.refreshConnectorPlatformAuthentication()
	if h.runtimeDistribution == "electron" {
		writeOAuthCompletePage(w, "Login complete", "Authentication completed. You can close this tab and return to CSGClaw.")
		return
	}
	w.Header().Set("Location", authCallbackResultRedirectURL(redirectURL, "success", ""))
	w.WriteHeader(http.StatusFound)
}

func authCallbackResultRedirectURL(rawReturnURL, result, reason string) string {
	u, err := url.Parse(strings.TrimSpace(rawReturnURL))
	if err != nil {
		return rawReturnURL
	}
	if u.Fragment != "" {
		fragment, err := url.Parse(u.Fragment)
		if err == nil {
			q := fragment.Query()
			q.Set("auth_result", result)
			if reason != "" {
				q.Set("auth_reason", reason)
			} else {
				q.Del("auth_reason")
			}
			fragment.RawQuery = q.Encode()
			u.Fragment = fragment.String()
			return u.String()
		}
	}
	q := u.Query()
	q.Set("auth_result", result)
	if reason != "" {
		q.Set("auth_reason", reason)
	} else {
		q.Del("auth_reason")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func setNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}

func (h *Handler) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req authLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if req.ReturnURL == "" {
		req.ReturnURL = r.Referer()
	}
	req.AdvertiseBaseURL = h.authAdvertiseBaseURL()
	if req.CallbackURL == "" {
		if isLocalReturnURL(req.ReturnURL) {
			req.CallbackURL = authLocalCallbackURL(r)
		}
		if req.CallbackURL == "" {
			req.CallbackURL = authAdvertisedCallbackURL(req.AdvertiseBaseURL)
		}
	}
	setNoStoreHeaders(w)
	// Apply the same network policy to custom site discovery and connection tests.
	if site := strings.TrimRight(strings.TrimSpace(req.OpenCSGBaseURL), "/"); site != "" && site != auth.DefaultOpenCSGBaseURL && site != auth.StageOpenCSGBaseURL && site != auth.QACSGHubBaseURL {
		req.discoveryClient = h.authSiteClient(r)
		defer req.discoveryClient.CloseIdleConnections()
	}
	resp, err := appAuthLogin(r, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) authAdvertiseBaseURL() string {
	if h != nil && h.advertiseBaseURL != "" {
		return h.advertiseBaseURL
	}
	if h == nil || strings.TrimSpace(h.configPath) == "" {
		return ""
	}
	cfg, _, err := h.loadBootstrapConfig()
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(cfg.Server.AdvertiseBaseURL), "/")
}

func writeOAuthCompletePage(w http.ResponseWriter, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(
		w,
		"<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width\"><title>%s</title></head><body><main><h1>%s</h1><p>%s</p></main></body></html>",
		html.EscapeString(title),
		html.EscapeString(title),
		html.EscapeString(message),
	)
}

func authAdvertisedCallbackURL(advertiseBaseURL string) string {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(advertiseBaseURL), "/"))
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/") + authCallbackPath
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func (h *Handler) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	status, err := appAuthLogout(h.accountService(), r)
	if err != nil {
		if errors.Is(err, driveworkspace.ErrUnmount) {
			writeAgentOperationError(w, err, http.StatusConflict)
			return
		}
		if errors.Is(err, relay.ErrDisconnectForAccountChange) {
			slog.Warn("disconnect AgenticHub before OpenCSG logout failed", "error", err)
			writeCodedAPIError(w, http.StatusBadGateway, "relay_disconnect_before_account_change_failed",
				"Could not disconnect AgenticHub channels. Please retry signing out.")
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.afterSignOut(r)
	writeJSON(w, http.StatusOK, status)
}

func (h *Handler) afterSignOut(r *http.Request) {
	h.resetEnvironmentSensitiveRuntimes()
	h.refreshConnectorPlatformAuthentication()
	if err := h.clearOpenCSGModelProviderCache(r.Context()); err != nil {
		slog.Warn("clear OpenCSG models after logout failed", "error", err)
	}
	h.syncAgentHubService(r)
}

func (h *Handler) syncAgentHubService(r *http.Request) {
	if h == nil || h.svc == nil {
		return
	}
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil {
		slog.Warn("sync agent Hub service after OpenCSG environment change failed", "error", err)
		return
	}
	h.agentRuntime.SetHubService(hubSvc)
}

func (h *Handler) resetEnvironmentSensitiveRuntimes() {
	if h == nil {
		return
	}
	reset := h.environmentRuntimeReset
	if reset == nil && h.svc != nil {
		reset = h.agentRuntime.ResetSandboxRuntimes
	}
	if reset == nil {
		return
	}
	if err := reset(); err != nil {
		slog.Warn("reset sandbox runtimes after OpenCSG environment change failed", "error", err)
	}
}

func (h *Handler) clearOpenCSGModelProviderCache(ctx context.Context) error {
	if h == nil || strings.TrimSpace(h.configPath) == "" {
		return nil
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg, path, err := h.loadBootstrapConfig()
	if err != nil {
		return err
	}
	models, changed := agent.ClearModelProviderCachedState(cfg.Models, agent.ModelProviderIDOpenCSG)
	if !changed {
		return nil
	}
	cfg.Models = models
	return h.saveModelProvidersConfig(ctx, path, cfg)
}

func authLocalCallbackURL(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := strings.TrimSpace(r.Host)
	if host == "" && r.URL != nil {
		host = strings.TrimSpace(r.URL.Host)
	}
	if !isLocalRequestHost(host) {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	u := url.URL{
		Scheme: scheme,
		Host:   host,
		Path:   authCallbackPath,
	}
	return u.String()
}

func isLocalReturnURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return false
	}
	return isLocalRequestHost(u.Host)
}

func isLocalRequestHost(hostport string) bool {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return false
	}
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func bearerToken(authHeader string) string {
	const prefix = "bearer "
	authHeader = strings.TrimSpace(authHeader)
	if len(authHeader) <= len(prefix) || strings.ToLower(authHeader[:len(prefix)]) != prefix {
		return ""
	}
	return strings.TrimSpace(authHeader[len(prefix):])
}

func cloneURLValues(values url.Values) url.Values {
	cloned := make(url.Values, len(values))
	for key, list := range values {
		cloned[key] = append([]string(nil), list...)
	}
	return cloned
}
