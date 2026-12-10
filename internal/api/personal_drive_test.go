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
	h := new(Handler)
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
	previous := ""
	for _, user := range []string{"alice", "bob"} {
		if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: auth.Account{UserID: user, UserUUID: "uuid-" + user, Name: "Display name", BaseURL: auth.StageCSGHubBaseURL}}); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var personal driveworkspace.PersonalDrive
		fetch(h.handlePersonalDrive, "{}", &personal)
		if !strings.HasPrefix(personal.ID, "personal-") || personal.ID == previous || personal.User != user || filepath.Dir(filepath.Dir(personal.Point)) != home || filepath.Base(filepath.Dir(personal.Point)) != "CSGDrive" {
			t.Fatalf("invalid personal drive for %s", user)
		}
		after, err := os.ReadFile(statePath)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("Drive lookup changed local state", err)
		}
		previous = personal.ID
	}
}

func TestDriveOperationsRejectUnconfiguredEnvironments(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	h := new(Handler)
	for _, site := range []string{auth.DefaultCSGHubBaseURL, "https://qa.opencsg.com", "https://custom.example.org"} {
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
