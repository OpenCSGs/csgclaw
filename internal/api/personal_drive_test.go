package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/auth"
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
	previous := ""
	for _, user := range []string{"alice", "bob"} {
		if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: auth.Account{UserID: user, Name: "Display name", BaseURL: auth.StageCSGHubBaseURL}}); err != nil {
			t.Fatal(err)
		}
		var personal driveworkspace.SavedResource
		fetch(h.handlePersonalDrive, "{}", &personal)
		if !driveworkspace.IsPersonalDrive(personal.ID) || personal.ID == previous || personal.User != user || personal.Point == "" {
			t.Fatalf("invalid personal drive for %s", user)
		}
		var legacy []driveworkspace.SavedResource
		fetch(h.handleDriveResources, `{"include_personal":true}`, &legacy)
		if len(legacy) != 1 || legacy[0].ID != personal.ID {
			t.Fatalf("expected only the current user's drive")
		}
		previous = personal.ID
	}
}
