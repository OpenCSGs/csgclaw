package driveworkspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	testUserUUID       = "550e8400-e29b-41d4-a716-446655440000"
	testBucket         = testUserUUID
	testAssignedBucket = "personal-42"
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
	for site, label := range map[string]string{
		auth.DefaultOpenCSGBaseURL: "hub",
		auth.StageOpenCSGBaseURL:   "opencsg-stg",
		auth.QACSGHubBaseURL:       "qa",
		"https://qa.example.org":   "qa.example.org",
	} {
		session, err := sessionForAccount(auth.Account{UserID: "alice", OpenCSGBaseURL: site + "/"})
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
	id := session.accountKey()
	m := Manager{mounts: map[string]*mount{id: {rcloneControl: rcloneControl{address: server.URL, done: make(chan struct{})}}}}
	changedEndpoint := session.account
	changedEndpoint.LoginMethod = auth.LoginMethodToken
	changedEndpoint.OpenCSGBaseURL = auth.StageOpenCSGBaseURL
	changedEndpoint.BaseURL = "https://api.example.org"
	for _, next := range []auth.Account{{}, changedEndpoint, {BaseURL: session.account.BaseURL, UserID: "bob", UserUUID: "uuid-bob"}} {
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
		{"darwin", "nfsmount", "3s", map[string]any{"ExtraOptions": []string{"locallocks", "actimeo=1", "nonegnamecache", "rsize=262144"}}},
		{"linux", "mount2", "250ms", map[string]any{"AttrTimeout": "250ms"}},
		{"windows", "cmount", "2s", map[string]any{"AttrTimeout": "1s"}},
	} {
		t.Run(test.os, func(t *testing.T) {
			method, opts, vfs, err := mountOptions(test.os)
			if err != nil || method != test.method || !reflect.DeepEqual(opts, test.opts) {
				t.Fatalf("mount options: %s, %v, %v", method, opts, err)
			}
			want := map[string]any{"CacheMode": "writes", "WriteBack": "2s", "PollInterval": "0s", "DirCacheTime": test.dirCache}
			if test.os == "darwin" {
				want["CacheMode"] = "full"
				want["ChunkSize"] = 4 << 20
				want["ChunkStreams"] = 4
				want["CacheMaxSize"] = int64(2 << 30)
				want["CacheMinFreeSpace"] = int64(1 << 30)
			}
			if !reflect.DeepEqual(vfs, want) {
				t.Fatalf("VFS options: got %v, want %v", vfs, want)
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
	for _, tc := range []struct{ site, domain string }{
		{auth.DefaultOpenCSGBaseURL, "opencsg.com"},
		{auth.StageOpenCSGBaseURL, "opencsg-stg.com"},
		{auth.QACSGHubBaseURL, "qa.opencsg.com"},
		{"https://yan.opencsg.com", "yan.opencsg.com"},
		{"https://openeast.opencsg.com", "openeast.opencsg.com"},
		{"https://aihub.gxzs.top", "aihub.gxzs.top"},
		{"https://opencsg.io", "opencsg.io"},
		{"https://Site.Example.org:8443/platform", "site.example.org"},
	} {
		env := auth.EnvironmentForOpenCSGBaseURL(tc.site)
		session, err := sessionForAccount(auth.Account{OpenCSGBaseURL: tc.site + "/", BaseURL: env.CSGHubBaseURL})
		if err != nil {
			t.Fatalf("%s: %v", tc.site, err)
		}
		if got := session.endpoints; got.HubURL != env.CSGHubBaseURL || got.SiteHost != tc.domain {
			t.Errorf("unexpected Drive endpoints for %s: %+v", tc.site, got)
		}
	}
}

func TestDriveUsesSignedInHubWithPublicSite(t *testing.T) {
	account := auth.Account{LoginMethod: auth.LoginMethodToken, BaseURL: "http://hub.internal", OpenCSGBaseURL: "https://yan.opencsg.com"}
	session, err := sessionForAccount(account)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.endpoints; got.HubURL != account.BaseURL || got.HubName != "yan.opencsg.com" {
		t.Fatalf("unexpected Drive endpoints: %+v", got)
	}
}

func TestDriveIDUsesOnlyUserUUIDAndUserID(t *testing.T) {
	s := Session{
		account:   auth.Account{BaseURL: "https://example.org", UserUUID: "uuid-alice", UserID: "alice"},
		endpoints: endpoints{HubURL: "https://example.org"},
	}
	want := s.DriveID()
	s.account.BaseURL = "https://api.example.org"
	s.endpoints.HubURL = s.account.BaseURL
	if s.DriveID() != want {
		t.Fatal("endpoint changes must preserve the Drive ID")
	}
	s.account.UserUUID = "another-uuid"
	if s.DriveID() == want {
		t.Fatal("different UUIDs shared a Drive ID")
	}
	s.account.UserUUID, s.account.UserID = "uuid-alice", "bob"
	if s.DriveID() == want {
		t.Fatal("different usernames shared a Drive ID")
	}
}

func TestLegacyDriveIdentity(t *testing.T) {
	for _, hub := range []string{auth.DefaultCSGHubBaseURL, auth.StageCSGHubBaseURL, auth.QACSGHubBaseURL} {
		account := auth.Account{UserID: "alice", UserUUID: testUserUUID, BaseURL: hub + "/"}
		legacy, err := sessionForAccount(account)
		if err != nil {
			t.Fatal(err)
		}
		account.OpenCSGBaseURL = auth.EnvironmentForHubBaseURL(hub).OpenCSGBaseURL
		current, err := sessionForAccount(account)
		if err != nil || current.endpoints != legacy.endpoints || current.DriveID() != legacy.DriveID() {
			t.Errorf("Drive identity changed for %s: %+v, %+v, %v", hub, legacy.endpoints, current.endpoints, err)
		}
	}
}

func TestDriveRejectsInvalidSite(t *testing.T) {
	for _, site := range []string{
		"", "invalid", "file:///tmp", "http://site.example", "https://", "https://localhost", "https://127.0.0.1", "https://[::1]",
		"https://user@site.example", "https://site.example?query", "https://site.example#fragment", "https://bad..example",
	} {
		if _, err := sessionForAccount(auth.Account{OpenCSGBaseURL: site}); !errors.Is(err, ErrServiceUnavailable) {
			t.Errorf("invalid site %q: %v", site, err)
		}
	}
}

func TestDriveRejectsMismatchedLoginSite(t *testing.T) {
	account := auth.Account{BaseURL: auth.DefaultCSGHubBaseURL, OpenCSGBaseURL: "https://opencsg.com.example.org"}
	if _, err := sessionForAccount(account); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("mismatched login site: %v", err)
	}
}

func TestDriveRejectsInvalidHub(t *testing.T) {
	for _, hub := range []string{"file:///hub", "https://user@hub.example.org", "https://hub.example.org?token=x", "https://hub.example.org#fragment"} {
		account := auth.Account{LoginMethod: auth.LoginMethodToken, BaseURL: hub, OpenCSGBaseURL: auth.StageOpenCSGBaseURL}
		if _, err := sessionForAccount(account); !errors.Is(err, ErrServiceUnavailable) {
			t.Fatalf("accepted invalid Hub address %q", hub)
		}
	}
}

func testDriveService(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/v1/drive/iam/get-info" || r.ContentLength != 0 {
			t.Errorf("unexpected credential request: %s %s", r.Method, r.URL.RequestURI())
			http.NotFound(w, r)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(hub.Close)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	record, found, err := store.Load()
	if err != nil || !found {
		t.Fatal("missing test login", err)
	}
	record.Account.LoginMethod = auth.LoginMethodToken
	record.Account.OpenCSGBaseURL = auth.StageOpenCSGBaseURL
	record.Account.BaseURL = hub.URL
	if err := store.Save(record); err != nil {
		t.Fatal(err)
	}
}

func testDriveInfo(s3 string, c temporaryCredentials) map[string]any {
	return map[string]any{
		"user_uuid": testUserUUID, "bucket": testBucket, "quota_bytes": 256,
		"s3_endpoint": s3, "region": "us-east-1", "sts_credentials": c,
	}
}

func serveDriveInfo(t *testing.T, s3 string) {
	t.Helper()
	testDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-session" {
			t.Error("missing login token")
		}
		data := testDriveInfo(s3, temporaryCredentials{Key: "test-key", Secret: "test-secret", Token: "test-token", Expiration: time.Now().Add(time.Hour)})
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
}

func TestAssignedDriveBucket(t *testing.T) {
	login(t, "alice")
	const userUUID = "abC_123ef"
	testDriveService(t, func(w http.ResponseWriter, _ *http.Request) {
		data := testDriveInfo("https://s3.example.org", temporaryCredentials{Key: "temp", Secret: "secret", Token: "token", Expiration: time.Now().Add(time.Hour)})
		data["user_uuid"], data["bucket"] = userUUID, testAssignedBucket
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	session.account.UserUUID = userUUID
	home, err := loadDriveAccount(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	if home.UserUUID != userUUID || home.remote("file.txt") != "drive:"+testAssignedBucket+"/file.txt" {
		t.Fatal("expected the original account ID and assigned bucket")
	}
	session.account.UserUUID = strings.ToLower(userUUID)
	if _, err := loadDriveAccount(t.Context(), session); err == nil {
		t.Fatal("accepted a change in account ID case")
	}
}

func TestRefreshPersonalCredentials(t *testing.T) {
	login(t, "alice")
	var calls atomic.Int32
	testDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-session" {
			t.Error("missing login token")
		}
		call := calls.Add(1)
		exp := time.Now().Add(time.Hour)
		if call == 1 {
			exp = time.Now().Add(time.Minute)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"user_uuid": testUserUUID, "bucket": testBucket, "quota_bytes": 0,
			"s3_endpoint": "https://objects.example.org:9443", "region": "us-west-2",
			"sts_credentials": temporaryCredentials{Key: fmt.Sprintf("temp-%d", call), Secret: "secret", Token: "token", Expiration: exp},
		}})
	})
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	original, err := loadDriveAccount(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}

	if original.QuotaBytes == nil || *original.QuotaBytes != 0 {
		t.Fatal("expected explicit unlimited quota")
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
	if env["RCLONE_CONFIG_DRIVE_ENDPOINT"] != "https://objects.example.org:9443" || env["RCLONE_CONFIG_DRIVE_REGION"] != "us-west-2" {
		t.Fatal("rclone must use the storage endpoint and region returned by StarHub")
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
		t.Fatalf("idle provider made %d credential requests", n)
	}
	// Separate rclone processes share the same cached session.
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
	cached, err := loadDriveAccount(t.Context(), session)
	if err != nil || cached.Credentials.Key != "temp-2" || calls.Load() != 2 {
		t.Fatal("expected shared refreshed session", err)
	}
	for _, target := range []s3Target{
		{Bucket: testAssignedBucket, S3Endpoint: original.S3Endpoint, Region: original.Region},
		{Bucket: testBucket, S3Endpoint: "https://other.example.org", Region: original.Region},
		{Bucket: testBucket, S3Endpoint: original.S3Endpoint, Region: "different-region"},
	} {
		if _, err := currentDriveCredentials(t.Context(), original.owner, target); !errors.Is(err, ErrDriveDenied) {
			t.Fatalf("renewed credentials for a different S3 target: %v", err)
		}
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

func TestDriveEndpointNotFound(t *testing.T) {
	login(t, "alice")
	testDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadDriveAccount(t.Context(), session); !errors.Is(err, ErrEndpointUnavailable) {
		t.Fatalf("expected Drive endpoint unavailable, got %v", err)
	}
}

func TestRequiresTemporaryDriveCredentials(t *testing.T) {
	login(t, "alice")
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{"different user", "user_uuid", "other"},
		{"missing user", "user_uuid", ""},
		{"missing bucket", "bucket", ""},
		{"blank bucket", "bucket", " "},
		{"current directory", "bucket", "."},
		{"parent directory", "bucket", ".."},
		{"bucket with path", "bucket", "personal/files"},
		{"backslash", "bucket", `personal\files`},
		{"remote separator", "bucket", "drive:files"},
		{"control character", "bucket", "personal\x00files"},
		{"missing endpoint", "s3_endpoint", ""},
		{"invalid endpoint", "s3_endpoint", "file:///tmp"},
		{"embedded secret", "s3_endpoint", "https://user:pass@example.org"},
		{"query", "s3_endpoint", "https://example.org?token=x"},
		{"missing region", "region", ""},
		{"long-term keys only", "sts_credentials", nil},
		{"missing session token", "sts_credentials", temporaryCredentials{Key: "temp", Secret: "secret", Expiration: time.Now().Add(time.Hour)}},
		{"expired", "sts_credentials", temporaryCredentials{Key: "temp", Secret: "secret", Token: "token", Expiration: time.Now().Add(-time.Minute)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testDriveService(t, func(w http.ResponseWriter, _ *http.Request) {
				data := testDriveInfo("https://s3.example.org", temporaryCredentials{Key: "temp", Secret: "secret", Token: "token", Expiration: time.Now().Add(time.Hour)})
				data["credentials"] = map[string]string{"access_key_id": "long", "secret_access_key": "long"}
				data[tc.field] = tc.value
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			})
			session, err := CurrentSession()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loadDriveAccount(t.Context(), session); err == nil {
				t.Fatal("accepted invalid Drive credentials")
			}
		})
	}
}

func TestDriveRenewalFailure(t *testing.T) {
	login(t, "alice")
	var status atomic.Int32
	testDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if code := status.Load(); code != 0 {
			w.WriteHeader(int(code))
			return
		}
		data := testDriveInfo("https://s3.example.org", temporaryCredentials{Key: "temp", Secret: "secret", Token: "token", Expiration: time.Now().Add(2 * time.Minute)})
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = loadDriveAccount(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	status.Store(503)
	home, err := loadDriveAccount(t.Context(), session)
	if err != nil || home.Credentials.Key != "temp" {
		t.Fatalf("unexpired session: %v", err)
	}
	other := session
	other.accessToken = "replacement"
	if _, err = loadDriveAccount(t.Context(), other); !errors.Is(err, errCredentialsUnavailable) {
		t.Fatalf("reused session with different login token: %v", err)
	}
	for _, code := range []int32{http.StatusUnauthorized, http.StatusForbidden} {
		status.Store(code)
		if _, err = loadDriveAccount(t.Context(), session); !errors.Is(err, ErrDriveDenied) {
			t.Fatalf("did not propagate denial %d: %v", code, err)
		}
		status.Store(503)
		if _, err = loadDriveAccount(t.Context(), session); !errors.Is(err, errCredentialsUnavailable) {
			t.Fatalf("reused session after denial %d: %v", code, err)
		}
		status.Store(0)
		if _, err = loadDriveAccount(t.Context(), session); err != nil {
			t.Fatal(err)
		}
	}
	currentCredentials.Lock()
	currentCredentials.account.Credentials.Expiration = time.Now().Add(-time.Second)
	currentCredentials.Unlock()
	status.Store(503)
	if _, err = loadDriveAccount(t.Context(), session); !errors.Is(err, errCredentialsUnavailable) {
		t.Fatalf("reused expired session: %v", err)
	}
}
