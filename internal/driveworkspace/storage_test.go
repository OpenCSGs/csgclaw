package driveworkspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
)

const (
	testUserUUID = "550e8400-e29b-41d4-a716-446655440000"
	testBucket   = testUserUUID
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
	if err = store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: auth.Account{UserID: user, Name: "Display Name", UserUUID: testUserUUID, BaseURL: auth.StageCSGHubBaseURL}}); err != nil {
		t.Fatal(err)
	}
}

func TestPersonalMountDirectory(t *testing.T) {
	login(t, "alice")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for site, service := range endpointsBySite {
		u, err := url.Parse(site)
		if err != nil {
			t.Fatal(err)
		}
		label, _, _ := strings.Cut(u.Hostname(), ".")
		if service.HubName != label || names[label] {
			t.Fatalf("Hub %q needs a distinct mount name, got %q", site, service.HubName)
		}
		names[label] = true
		session, err := sessionForAccount(auth.Account{UserID: "alice", BaseURL: site + "/"})
		if err != nil {
			t.Fatal(err)
		}
		drive, err := session.PersonalDrive()
		if err != nil || drive.Point != filepath.Join(home, "CSGDrive", label, "alice") {
			t.Fatalf("mount point %q for %s: %v", drive.Point, site, err)
		}
		for _, user := range []string{"", ".", "..", "../alice", "alice/bob", `alice\bob`, "C:alice", "alice."} {
			session.account.UserID = user
			if _, err := session.PersonalDrive(); !errors.Is(err, ErrFilePath) {
				t.Errorf("invalid directory component %q: %v", user, err)
			}
		}
	}
}

func TestChangeAccountPreservesLoginWhenWritesCannotDrain(t *testing.T) {
	login(t, "alice")
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mount/listmounts":
			fmt.Fprint(w, `{"mountPoints":[{"mountPoint":"/drive"}]}`)
		case "/vfs/stats":
			fmt.Fprint(w, `{"diskCache":{"erroredFiles":1}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	id := session.DriveID()
	m := Manager{mounts: map[string]*mount{id: {rcloneControl: rcloneControl{address: server.URL, done: make(chan struct{})}}}}
	for _, next := range []auth.Account{{}, {BaseURL: session.account.BaseURL, UserID: "bob", UserUUID: "uuid-bob"}} {
		err := m.ChangeAccount(t.Context(), next, func() error { t.Fatal("committed login before writes drained"); return nil })
		if !errors.Is(err, ErrUnmount) || m.mounts[id] == nil {
			t.Fatalf("change account: %v", err)
		}
	}
	committed := false
	if err := m.ChangeAccount(t.Context(), session.account, func() error { committed = true; return nil }); err != nil || !committed || m.mounts[id] == nil {
		t.Fatalf("refresh account: %v", err)
	}
}

func TestMountOptions(t *testing.T) {
	for _, test := range []struct {
		os, method, dirCache string
		opts                 map[string]any
	}{
		{"darwin", "nfsmount", "3s", map[string]any{"ExtraOptions": []string{"locallocks", "actimeo=1", "nonegnamecache"}}},
		{"linux", "mount2", "250ms", map[string]any{"AttrTimeout": "250ms"}},
		{"windows", "cmount", "2s", map[string]any{"AttrTimeout": "1s"}},
	} {
		t.Run(test.os, func(t *testing.T) {
			method, opts, vfs, err := mountOptions(test.os)
			if err != nil || method != test.method || !reflect.DeepEqual(opts, test.opts) {
				t.Fatalf("mount options: %s, %v, %v", method, opts, err)
			}
			if vfs["DirCacheTime"] != test.dirCache || vfs["CacheMode"] != "writes" || vfs["WriteBack"] != "2s" || vfs["PollInterval"] != "0s" {
				t.Fatalf("VFS options: %v", vfs)
			}
		})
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

func TestDriveEndpointsBySite(t *testing.T) {
	for _, tc := range []struct{ site, iam, s3 string }{
		{"https://hub.opencsg.com/", "https://drive-iam.opencsg.com", "https://drive.opencsg.com"},
		{"https://opencsg-stg.com/", "https://drive-iam.opencsg-stg.com", "https://drive.opencsg-stg.com"},
		{"https://qa.opencsg.com/", "https://drive-iam.qa.opencsg.com", "https://drive.qa.opencsg.com"},
	} {
		session, err := sessionForAccount(auth.Account{BaseURL: tc.site})
		if err != nil {
			t.Fatalf("%s: %v", tc.site, err)
		}
		if got := session.endpoints; got.IAM != tc.iam || got.S3 != tc.s3 {
			t.Errorf("unexpected Drive endpoints for %s: %+v", tc.site, got)
		}
	}
}

func testDriveService(t *testing.T, s3 string, handler http.Handler) {
	t.Helper()
	iam := httptest.NewServer(handler)
	t.Cleanup(iam.Close)
	old := endpointsBySite[auth.StageCSGHubBaseURL]
	endpointsBySite[auth.StageCSGHubBaseURL] = endpoints{HubName: old.HubName, IAM: iam.URL, S3: s3}
	t.Cleanup(func() { endpointsBySite[auth.StageCSGHubBaseURL] = old })
}

func TestRefreshPersonalCredentials(t *testing.T) {
	login(t, "alice")
	var calls atomic.Int32
	testDriveService(t, "http://s3", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "user_uuid="+testUserUUID || r.Header.Get("Authorization") != "Bearer test-session" {
			t.Error("missing personal identity")
		}
		call := calls.Add(1)
		exp := time.Now().Add(time.Hour)
		if call == 1 {
			exp = time.Now().Add(time.Minute)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"user_uuid": testUserUUID, "bucket": testBucket, "credentials": map[string]string{"access_key_id": "long-term"}, "sts_credentials": temporaryCredentials{Key: fmt.Sprintf("temp-%d", call), Secret: "secret", Token: "token", Expiration: exp}})
	}))
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	original, err := loadIAM(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("AWS_ACCESS_KEY_ID", "unrelated")
	t.Setenv("RCLONE_CONFIG_DRIVE_SESSION_TOKEN", "unrelated")
	cmd := exec.Command("rclone")
	stop, err := original.configureRclone(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	env := map[string]string{}
	for _, e := range cmd.Env {
		k, v, _ := strings.Cut(e, "=")
		env[k] = v
	}
	if env["AWS_ACCESS_KEY_ID"] != "" || env["RCLONE_CONFIG_DRIVE_SESSION_TOKEN"] != "" || env["RCLONE_CONFIG_DRIVE_ENV_AUTH"] != "true" {
		t.Fatal("unexpected child credentials configuration")
	}
	endpoint := env["AWS_CONTAINER_CREDENTIALS_FULL_URI"]
	token := env["AWS_CONTAINER_AUTHORIZATION_TOKEN"]
	get := func(endpoint, auth string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", endpoint, nil)
		if err != nil {
			t.Error(err)
			return 0, ""
		}
		req.Header.Set("Authorization", auth)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return 0, ""
		}
		defer res.Body.Close()
		var out struct{ AccessKeyId, Token string }
		if res.StatusCode == 200 {
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.Token != "token" {
				t.Error("invalid temporary credentials response", err)
				return 0, ""
			}
		}
		return res.StatusCode, out.AccessKeyId
	}
	if status, _ := get(endpoint, "invalid"); status != 403 {
		t.Fatal("accepted invalid local credential")
	}
	// A provider inside the refresh window must remain idle until asked.
	time.Sleep(100 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("idle provider made %d getinfo calls", n)
	}
	// Separate rclone processes use independent local endpoints and one IAM cache.
	other := exec.Command("rclone")
	closeOther, err := original.configureRclone(other)
	if err != nil {
		t.Fatal(err)
	}
	defer closeOther()
	otherEnv := map[string]string{}
	for _, item := range other.Env {
		k, v, _ := strings.Cut(item, "=")
		otherEnv[k] = v
	}
	var wg sync.WaitGroup
	for _, e := range []map[string]string{env, otherEnv} {
		wg.Go(func() {
			status, key := get(e["AWS_CONTAINER_CREDENTIALS_FULL_URI"], e["AWS_CONTAINER_AUTHORIZATION_TOKEN"])
			if status != 200 || key != "temp-2" {
				t.Errorf("credential refresh: %d %q", status, key)
			}
		})
	}
	wg.Wait()
	cached, err := loadIAM(t.Context(), session)
	if err != nil || cached.Credentials.Key != "temp-2" || calls.Load() != 2 {
		t.Fatal("expected shared refreshed session", err)
	}
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	rec, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	rec.Account.UserUUID = "another-account"
	if err := store.Save(rec); err != nil {
		t.Fatal(err)
	}
	if status, _ := get(endpoint, token); status != 403 {
		t.Fatal("provider followed another account")
	}

}

func TestRequiresTemporaryDriveCredentials(t *testing.T) {
	login(t, "alice")
	for _, body := range []string{
		`{"user_uuid":"550e8400-e29b-41d4-a716-446655440001","bucket":"` + testBucket + `","sts_credentials":{"access_key_id":"temp","secret_access_key":"temp","session_token":"token","expiration":"2099-01-01T00:00:00Z"}}`,
		`{"user_id":"` + testUserUUID + `","bucket":"` + testBucket + `","sts_credentials":{"access_key_id":"temp","secret_access_key":"temp","session_token":"token","expiration":"2099-01-01T00:00:00Z"}}`,
		`{"user_uuid":"` + testUserUUID + `","bucket":"` + testBucket + `","credentials":{"access_key_id":"long","secret_access_key":"long"}}`,
		`{"user_uuid":"` + testUserUUID + `","bucket":"` + testBucket + `","sts_credentials":{"access_key_id":"temp","secret_access_key":"temp","expiration":"2099-01-01T00:00:00Z"}}`,
		`{"user_uuid":"` + testUserUUID + `","bucket":"` + testBucket + `","sts_credentials":{"access_key_id":"temp","secret_access_key":"temp","session_token":"token","expiration":"2000-01-01T00:00:00Z"}}`,
	} {
		testDriveService(t, "http://s3", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		session, err := CurrentSession()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := loadIAM(t.Context(), session); err == nil {
			t.Fatal("accepted an incomplete or expired session")
		}
	}
}

func TestIAMRenewalFailure(t *testing.T) {
	login(t, "alice")
	var status atomic.Int32
	testDriveService(t, "http://s3", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := status.Load(); code != 0 {
			w.WriteHeader(int(code))
			return
		}
		_ = json.NewEncoder(w).Encode(account{UserUUID: testUserUUID, Bucket: testBucket, Credentials: temporaryCredentials{Key: "temp", Secret: "secret", Token: "token", Expiration: time.Now().Add(2 * time.Minute)}})
	}))
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = loadIAM(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	status.Store(503)
	home, err := loadIAM(t.Context(), session)
	if err != nil || home.Credentials.Key != "temp" {
		t.Fatalf("unexpired session: %v", err)
	}
	other := session
	other.accessKey = "replacement"
	if _, err = loadIAM(t.Context(), other); !errors.Is(err, errIAMUnavailable) {
		t.Fatalf("reused session with different access key: %v", err)
	}
	status.Store(403)
	if _, err = loadIAM(t.Context(), session); !errors.Is(err, ErrDriveDenied) {
		t.Fatalf("did not propagate denial: %v", err)
	}
	status.Store(503)
	if _, err = loadIAM(t.Context(), session); !errors.Is(err, errIAMUnavailable) {
		t.Fatalf("reused session after denial: %v", err)
	}
	status.Store(0)
	if _, err = loadIAM(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	currentCredentials.Lock()
	currentCredentials.account.Credentials.Expiration = time.Now().Add(-time.Second)
	currentCredentials.Unlock()
	status.Store(503)
	if _, err = loadIAM(t.Context(), session); !errors.Is(err, errIAMUnavailable) {
		t.Fatalf("reused expired session: %v", err)
	}
}
