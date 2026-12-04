package api

import (
	"mime"
	"net/http"
	"net/url"
)

// Probe using the same method and browser headers as the generation requests.
func (h *Handler) getDescriptionAccess(w http.ResponseWriter, r *http.Request) {
	interpret := r.URL.Query().Get("operation") == "interpret"
	if interpret {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Allowed bool `json:"allowed"`
	}{Allowed: h.descriptionRequestAllowed(r, interpret)})
}

func (h *Handler) descriptionAccessPreflight(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("operation") != "interpret" {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	interpretationPreflight(w, r)
}

func interpretationPreflight(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) authorizeDescriptionRequest(allowRemoteBrowser bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if allowRemoteBrowser {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			}
			if !h.descriptionRequestAllowed(r, allowRemoteBrowser) {
				writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "AI request requires an authorized browser or management credential")
				return
			}
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				writeCodedAPIError(w, http.StatusUnsupportedMediaType, "invalid_request", "JSON is required")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			next.ServeHTTP(w, r)
		})
	}
}

func (h *Handler) descriptionRequestAllowed(r *http.Request, allowRemoteBrowser bool) bool {
	if appRequestAgentID(r) != "" || r.Header.Get("X-CSGClaw-Caller-Agent") != "" {
		return false
	}
	if header := r.Header.Get("Authorization"); header != "" {
		return h.validServerCredential(header)
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.Hostname() == "" || origin.User != nil ||
		origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}
	if allowRemoteBrowser {
		return origin.Scheme == "http" || origin.Scheme == "https"
	}
	if !localWorkspaceClient(r) || origin.Host != r.Host {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return origin.Scheme == scheme
}

func (h *Handler) localManagementRequestAllowed(r *http.Request) bool {
	return h.descriptionRequestAllowed(r, false)
}
