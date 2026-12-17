package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"csgclaw/internal/auth"
	"csgclaw/internal/driveworkspace"
)

type openDriveWorkspace struct {
	AgentWorkspace
	root     *os.Root
	mounted  bool
	resource string
}

func (ws openDriveWorkspace) DriveFilesRoot(_ context.Context, _ driveworkspace.Session, resource string, requireMount bool) (*os.Root, error) {
	expected := ws.resource
	if expected == "" {
		expected = "saved-resource"
	}
	if resource != expected {
		return nil, driveworkspace.ErrAccountChanged
	}
	if requireMount && !ws.mounted {
		return nil, driveworkspace.ErrMountUnavailable
	}
	return ws.root, nil
}

func signInDriveTestAccount(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	saveDriveTestAccount(t)
}

// The caller has already isolated the home directory.
func saveDriveTestAccount(t *testing.T) {
	t.Helper()
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-token"}, Account: auth.Account{UserID: "alice", UserUUID: "uuid-alice", BaseURL: auth.StageCSGHubBaseURL}}); err != nil {
		t.Fatal(err)
	}
}

func TestDriveFileOpen(t *testing.T) {
	testDriveAuthModes(t, testDriveFileOpen)
}

func testDriveFileOpen(t *testing.T, noAuth bool) {
	signInDriveTestAccount(t)
	root := t.TempDir()
	bounded, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer bounded.Close()
	if err := os.Mkdir(filepath.Join(root, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	file := "folder/report 1.txt"
	if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path, origin string
		status             int
		dir                bool
	}{
		{"file", file, "http://localhost", 204, false},
		{"folder", "folder", "http://localhost", 204, true},
		{"invalid", "../outside", "http://localhost", 400, false},
		{"missing", "unknown", "http://localhost", 400, false},
		{"foreign origin", file, "https://example.com", 403, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h := &Handler{serverNoAuth: noAuth, workspace: openDriveWorkspace{root: bounded}, workspaceOpener: func(_ context.Context, path, target string, dir bool) error {
				called = true
				if path != filepath.Join(root, tc.path) || target != "system" || dir != tc.dir {
					t.Errorf("unexpected open %q %q %t", path, target, dir)
				}
				return nil
			}}
			body, _ := json.Marshal(map[string]string{"drive_id": "saved-resource", "path": tc.path})
			r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/files/open", strings.NewReader(string(body)))
			r.RemoteAddr = "127.0.0.1:1234"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", tc.origin)
			w := httptest.NewRecorder()
			h.handleDriveFileOpen(w, r)
			want := tc.status
			if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
				want = http.StatusForbidden
			}
			if w.Code != want || called != (want == 204) {
				t.Fatalf("status=%d called=%t: %s", w.Code, called, w.Body.String())
			}
		})
	}
}
