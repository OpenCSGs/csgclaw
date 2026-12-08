package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDriveOperationsRequireLocalManagementAndLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h := new(Handler)
	for _, op := range []struct {
		path   string
		handle http.HandlerFunc
	}{{"personal", h.handlePersonalDrive}, {"directories", h.handleDriveDirectories}, {"connect", h.handleDriveConnect}, {"resources", h.handleDriveResources}, {"resources/save", h.handleDriveResourceSave}, {"resources/remove", h.handleDriveResourceRemove}, {"defaults", h.handleDriveDefaults}, {"files/list", h.handleDriveFileList}, {"files/folder-counts", h.handleDriveChildFolderCounts}, {"files/mkdir", h.handleDriveFileMkdir}, {"files/upload", h.handleDriveFileUpload}, {"files/content", h.handleDriveFileContent}} {
		for _, c := range []struct {
			name, origin, body string
			status             int
		}{
			{"foreign origin", "http://example.org", "{}", http.StatusUnauthorized},
			{"signed out", "http://localhost", `{}`, http.StatusUnauthorized},
		} {
			t.Run(op.path+"/"+c.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/"+op.path, strings.NewReader(c.body))
				req.RemoteAddr = "127.0.0.1:1234"
				req.Header.Set("Origin", c.origin)
				w := httptest.NewRecorder()
				op.handle(w, req)
				if w.Code != c.status {
					t.Fatalf("status %d, want %d", w.Code, c.status)
				}
			})
		}
	}
}
