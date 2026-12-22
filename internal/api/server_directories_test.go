package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestServerDirectoriesReturnsOnlyFolders(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "项目 A")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}

	h := &Handler{serverAccessToken: "test-management"}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/local/directories?path="+url.QueryEscape(root), nil)
	req.Header.Set("Authorization", "Bearer test-management")
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}

	var listing struct {
		Path        string
		Parent      string
		Directories []serverDirectory
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Path != root || listing.Parent != filepath.Dir(root) ||
		len(listing.Directories) != 1 || listing.Directories[0] != (serverDirectory{Name: "项目 A", Path: directory}) {
		t.Fatalf("listing = %+v", listing)
	}
}

func TestServerDirectoriesPreservesTrailingSpace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows normalizes trailing spaces in directory names")
	}
	root := t.TempDir()
	exact := filepath.Join(root, "project ")
	for _, path := range []string{filepath.Join(root, "project"), exact} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{serverNoAuth: true}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/local/directories?path="+url.QueryEscape(exact), nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, req)
	var listing struct{ Path string }
	if err := json.Unmarshal(w.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || listing.Path != exact {
		t.Fatalf("status = %d, path = %q, want %q", w.Code, listing.Path, exact)
	}
}

func TestServerDirectoriesAccessAndPathValidation(t *testing.T) {
	tests := []struct {
		name, authorization, path string
		noAuth                    bool
		status                    int
	}{
		{"requires authentication", "", t.TempDir(), false, http.StatusUnauthorized},
		{"honors no-auth deployment", "", t.TempDir(), true, http.StatusOK},
		{"rejects agent credential even in no-auth", "Bearer agent.test", t.TempDir(), true, http.StatusForbidden},
		{"rejects relative path", "", "../workspace", true, http.StatusBadRequest},
		{"rejects missing directory", "", filepath.Join(t.TempDir(), "missing"), true, http.StatusBadRequest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			h := &Handler{serverNoAuth: test.noAuth}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/local/directories?path="+url.QueryEscape(test.path), nil)
			req.Header.Set("Authorization", test.authorization)
			w := httptest.NewRecorder()
			h.Routes().ServeHTTP(w, req)
			if w.Code != test.status {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, test.status, w.Body)
			}
		})
	}
}

func TestServerDirectoriesAllowsSameOriginLoopbackWithoutBearer(t *testing.T) {
	h := &Handler{serverAccessToken: "test-management"}
	path := "http://127.0.0.1:18080/api/v1/local/directories?path=" + url.QueryEscape(t.TempDir())
	for _, site := range []string{"same-origin", "cross-site"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, req)
		if site == "same-origin" && w.Code != http.StatusOK {
			t.Fatalf("local status = %d, body = %s", w.Code, w.Body)
		}
		if site == "cross-site" && (w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "server_directory_unauthorized")) {
			t.Fatalf("cross-site status = %d, body = %s", w.Code, w.Body)
		}
	}
}
