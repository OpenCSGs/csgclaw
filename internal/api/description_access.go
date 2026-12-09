package api

import (
	"mime"
	"net/http"
	"net/url"
)

// Probe using the same method and browser headers as the generation requests.
func (h *Handler) getDescriptionAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Allowed bool `json:"allowed"`
	}{Allowed: h.descriptionRequestAllowed(r)})
}

func descriptionPreflight(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) authorizeDescriptionRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if !h.descriptionRequestAllowed(r) {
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

func (h *Handler) descriptionRequestAllowed(r *http.Request) bool {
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
	return origin.Scheme == "http" || origin.Scheme == "https"
}
