package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDriveDirectoriesUsesBackendIdentity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h := new(Handler)
	for _, c := range []struct {
		name, origin, body string
		status             int
	}{
		{"foreign origin", "http://example.org", "{}", http.StatusUnauthorized},
		{"signed out", "http://localhost", `{"user_id":"other"}`, http.StatusUnauthorized},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/directories", strings.NewReader(c.body))
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Origin", c.origin)
			w := httptest.NewRecorder()
			h.handleDriveDirectories(w, req)
			if w.Code != c.status {
				t.Fatalf("status %d, want %d", w.Code, c.status)
			}
		})
	}
}
