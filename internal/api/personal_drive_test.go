package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/driveworkspace"
)

func TestPersonalDriveResolvesFromSignedInAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{serverNoAuth: true}
	fetch := func(handler http.HandlerFunc, body string, out any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://localhost/", strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Origin", "http://localhost")
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != 200 {
			t.Fatalf("status %d", w.Code)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	statePath, err := config.DefaultStatePath()
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string)
	for _, tc := range []struct{ user, site, directory string }{
		{"alice", auth.StageOpenCSGBaseURL, "opencsg-stg"},
		{"bob", auth.StageOpenCSGBaseURL, "opencsg-stg"},
		{"bob", auth.QACSGHubBaseURL, "qa"},
		{"bob", auth.DefaultOpenCSGBaseURL, "hub"},
		{"bob", "https://yan.opencsg.com", "yan.opencsg.com"},
		{"bob", "https://openeast.opencsg.com", "openeast.opencsg.com"},
	} {
		env := auth.EnvironmentForOpenCSGBaseURL(tc.site)
		account := auth.Account{
			UserID: tc.user, UserUUID: "uuid-" + tc.user, Name: "Display name",
			OpenCSGBaseURL: env.OpenCSGBaseURL, BaseURL: env.CSGHubBaseURL,
		}
		if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: account}); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var personal driveworkspace.PersonalDrive
		fetch(h.handlePersonalDrive, "{}", &personal)
		if !strings.HasPrefix(personal.ID, "personal-") || personal.User != tc.user || personal.Point != filepath.Join(home, "CSGDrive", tc.directory, tc.user) {
			t.Fatalf("invalid personal drive for %s on %s: %+v", tc.user, tc.site, personal)
		}
		if id, ok := ids[tc.user]; ok && id != personal.ID {
			t.Fatalf("Drive ID changed for %s on %s", tc.user, tc.site)
		}
		ids[tc.user] = personal.ID
		after, err := os.ReadFile(statePath)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("Drive lookup changed local state", err)
		}
	}
	if ids["alice"] == ids["bob"] {
		t.Fatal("different users shared a Drive ID")
	}
}

func TestDriveOperationsRejectUnknownLegacyHub(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{serverNoAuth: true}
	for _, site := range []string{"https://hub.opencsg.com.example.org", "https://custom.example.org"} {
		t.Run(site, func(t *testing.T) {
			if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: auth.Account{UserID: "alice", UserUUID: "uuid-alice", BaseURL: site}}); err != nil {
				t.Fatal(err)
			}
			for _, op := range []http.HandlerFunc{h.handlePersonalDrive, h.handleDriveFileList, h.handleDriveFileMkdir, h.handleDriveFileDelete} {
				r := httptest.NewRequest(http.MethodPost, "http://localhost/", strings.NewReader("{}"))
				r.RemoteAddr = "127.0.0.1:1234"
				r.Header.Set("Origin", "http://localhost")
				w := httptest.NewRecorder()
				op(w, r)
				var body struct{ Error struct{ Code string } }
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusForbidden || body.Error.Code != driveworkspace.ErrServiceUnavailable.Error() {
					t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
				}
			}
		})
	}
}
