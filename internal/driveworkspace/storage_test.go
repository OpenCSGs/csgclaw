package driveworkspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
)

func login(t *testing.T, user string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: auth.Account{UserID: user, Name: "Display Name", UserUUID: "account-uuid", BaseURL: auth.StageCSGHubBaseURL}}); err != nil {
		t.Fatal(err)
	}
}

func TestMountOptions(t *testing.T) {
	for _, test := range []struct{ os, method, dir string }{{"darwin", "nfsmount", "1s"}, {"linux", "mount2", "250ms"}, {"windows", "cmount", "250ms"}} {
		method, _, vfs, err := mountOptions(test.os)
		if err != nil || method != test.method || vfs["DirCacheTime"] != test.dir || vfs["CacheMode"] != "writes" || vfs["WriteBack"] != "0s" {
			t.Fatal(test.os, method, vfs, err)
		}
	}
}

func TestPrepareMountParent(t *testing.T) {
	login(t, "alice")
	root := t.TempDir()
	point := filepath.Join(root, "missing", "nested", "workspace")
	var m Manager
	for range 2 {
		if _, err := m.prepareMountParent(point); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(filepath.Dir(point)); err != nil || !info.IsDir() {
		t.Fatalf("expected parent directories: %v", err)
	}
	if _, err := os.Lstat(point); !os.IsNotExist(err) {
		t.Fatalf("mount directory should be left for the mount driver: %v", err)
	}
}

func TestPrepareMountParentOutsideManagedDirectories(t *testing.T) {
	login(t, "alice")
	home, err := config.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	active, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := Manager{mounts: map[string]*mount{"worker": {PersonalDrive: PersonalDrive{Point: active}}}}
	for _, root := range []string{home, active} {
		point := filepath.Join(root, "missing", "workspace")
		if _, err := m.prepareMountParent(point); err == nil {
			t.Fatalf("accepted path inside %s", root)
		}
		if _, err := os.Lstat(filepath.Dir(point)); !os.IsNotExist(err) {
			t.Fatalf("unexpected parent directory in %s: %v", root, err)
		}
	}
}

func TestMountNeverHidesFiles(t *testing.T) {
	point := t.TempDir()
	if err := os.WriteFile(filepath.Join(point, "keep"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := preparePoint(point); err == nil {
		t.Fatal("accepted nonempty mount directory")
	}
}

func testDriveService(t *testing.T, s3 string, handler http.Handler) {
	t.Helper()
	iam := httptest.NewServer(handler)
	t.Cleanup(iam.Close)
	old := endpointsBySite[auth.StageCSGHubBaseURL]
	endpointsBySite[auth.StageCSGHubBaseURL] = endpoints{IAM: iam.URL, S3: s3}
	t.Cleanup(func() { endpointsBySite[auth.StageCSGHubBaseURL] = old })
}

func TestRefreshPersonalCredentials(t *testing.T) {
	login(t, "alice")
	calls := 0
	testDriveService(t, "http://s3", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("user_id") != "alice" || r.Header.Get("Authorization") != "Bearer test-session" {
			t.Error("missing personal identity")
		}
		calls++
		exp := time.Now().Add(time.Hour)
		if calls == 1 {
			exp = time.Now().Add(time.Minute)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"user_id": "alice", "bucket": "alice", "credentials": map[string]string{"access_key_id": "long-term"}, "sts_credentials": temporaryCredentials{Key: fmt.Sprintf("temp-%d", calls), Secret: "secret", Token: "token", Expiration: exp}})
	}))
	session, err := currentSession()
	if err != nil {
		t.Fatal(err)
	}
	original, err := loadIAM(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	drive, err := session.personalDrive()
	if err != nil {
		t.Fatal(err)
	}
	var updates int
	rc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Command, Fs string
			Opt         map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/backend/command" || payload.Command != "set" || payload.Fs != "drive:alice" || payload.Opt["access_key_id"] != "temp-2" || payload.Opt["session_token"] != "token" || payload.Opt["secret_access_key"] != "secret" {
			t.Error("incorrect live S3 credentials update")
		}
		updates++
	}))
	defer rc.Close()
	p := mount{PersonalDrive: drive, address: rc.URL}
	if _, err := p.updateCredentials(t.Context(), original); err != nil {
		t.Fatal(err)
	}
	cached, err := loadIAM(t.Context(), session)
	if err != nil || cached.Credentials.Key != "temp-2" || calls != 2 || updates != 1 {
		t.Fatal("expected one refresh and reuse of the refreshed session", err)
	}
	if !slices.Contains(cached.environment(), "RCLONE_CONFIG_DRIVE_SESSION_TOKEN=token") {
		t.Fatal("session token missing from rclone configuration")
	}
	p.ID = "changed"
	if _, err := p.updateCredentials(t.Context(), original); !errors.Is(err, ErrAccountChanged) || updates != 1 {
		t.Fatal("updated an unrelated mount", err)
	}
}

func TestRequiresTemporaryDriveCredentials(t *testing.T) {
	login(t, "alice")
	for _, body := range []string{
		`{"user_id":"alice","bucket":"alice","credentials":{"access_key_id":"long","secret_access_key":"long"}}`,
		`{"user_id":"alice","bucket":"alice","sts_credentials":{"access_key_id":"temp","secret_access_key":"temp","expiration":"2099-01-01T00:00:00Z"}}`,
		`{"user_id":"alice","bucket":"alice","sts_credentials":{"access_key_id":"temp","secret_access_key":"temp","session_token":"token","expiration":"2000-01-01T00:00:00Z"}}`,
	} {
		testDriveService(t, "http://s3", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		session, err := currentSession()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := loadIAM(t.Context(), session); err == nil {
			t.Fatal("accepted an incomplete or expired session")
		}
	}
}
