package api

import (
	"csgclaw/internal/auth"
	"fmt"
	"html"
	"net/http"
)

const appOAuthCallbackPath = "/api/v1/connectors/oauth/callback"

// handleAppResourceOAuthStart starts browser authorization for a saved global
// OAuth2 connector resource and returns the provider authorization URL.
func (h *Handler) handleAppResourceOAuthStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.apps == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "apps_unavailable", "App service is unavailable")
		return
	}
	callbackURL, err := auth.SandboxOAuthCallbackURL()
	if err != nil {
		writeCodedAPIError(w, http.StatusBadGateway, "app_oauth_callback_unavailable", "OAuth callback is unavailable")
		return
	}
	if callbackURL == "" {
		callbackURL = localRequestCallbackURL(r, appOAuthCallbackPath)
	}
	if callbackURL == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "app_oauth_callback_unavailable", "OAuth sign-in requires CSGClaw to be opened via localhost")
		return
	}
	result, err := h.apps.StartOAuth(r.Context(), pathValue(r, "resource_id"), callbackURL)
	if err != nil {
		writeConnectorError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

// handleAppResourceOAuthCallback completes the browser redirect for any OAuth2
// connector resource. State lookup selects the pending flow; responses never
// echo provider errors or tokens back to the browser.
func (h *Handler) handleAppResourceOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.apps == nil {
		writeOAuthCallbackHTML(w, http.StatusServiceUnavailable, "Connector authorization unavailable", "Return to CSGClaw and try again.")
		return
	}
	if err := h.apps.ResolveOAuthCallback(r.URL.Query()); err != nil {
		writeOAuthCallbackHTML(w, http.StatusBadRequest, "Authorization request expired", "Return to CSGClaw and start sign-in again.")
		return
	}
	if r.URL.Query().Get("error") != "" {
		writeOAuthCallbackHTML(w, http.StatusOK, "Authorization was not completed", "Return to CSGClaw for details and try again.")
		return
	}
	writeOAuthCallbackHTML(w, http.StatusOK, "Authorization received", "You can close this tab and return to CSGClaw.")
}

func writeOAuthCallbackHTML(w http.ResponseWriter, status int, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>%s</title></head><body><h1>%s</h1><p>%s</p></body></html>",
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(message))
}
