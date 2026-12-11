package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type serverDirectory struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (h *Handler) handleServerDirectories(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if appRequestAgentID(r) != "" || r.Header.Get("X-CSGClaw-Caller-Agent") != "" ||
		strings.HasPrefix(r.Header.Get("Authorization"), "Bearer agent.") {
		writeCodedAPIError(w, http.StatusForbidden, "agent_access_denied", "Agent cannot browse server directories")
		return
	}
	if !h.localManagementRequestAllowed(r) && !h.validateServerAccessToken(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="csgclaw"`)
		writeCodedAPIError(w, http.StatusUnauthorized, "server_directory_unauthorized", "Browsing server directories requires service authentication")
		return
	}
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		var err error
		path, err = os.UserHomeDir()
		if err != nil {
			writeCodedAPIError(w, http.StatusServiceUnavailable, "server_directory_unavailable", "Server home directory is unavailable")
			return
		}
	}
	if !filepath.IsAbs(path) {
		writeCodedAPIError(w, http.StatusBadRequest, "server_directory_unavailable", "An absolute server path is required")
		return
	}
	path = filepath.Clean(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "server_directory_unavailable", "Cannot list the requested server directory")
		return
	}
	directories := []serverDirectory{}
	for _, entry := range entries {
		if entry.IsDir() {
			directories = append(directories, serverDirectory{Name: entry.Name(), Path: filepath.Join(path, entry.Name())})
		}
	}
	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	writeJSON(w, http.StatusOK, struct {
		Path        string            `json:"path"`
		Parent      string            `json:"parent"`
		Directories []serverDirectory `json:"directories"`
	}{path, parent, directories})
}
