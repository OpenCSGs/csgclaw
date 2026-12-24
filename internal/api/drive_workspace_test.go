package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/driveworkspace"
)

func testDriveAuthModes(t *testing.T, run func(*testing.T, bool)) {
	t.Helper()
	for _, noAuth := range []bool{false, true} {
		t.Run(fmt.Sprintf("no_auth=%t", noAuth), func(t *testing.T) { run(t, noAuth) })
	}
}

func TestDriveOperationsRequireLogin(t *testing.T) {
	testDriveAuthModes(t, testDriveOperationsRequireLogin)
}

func testDriveOperationsRequireLogin(t *testing.T, noAuth bool) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h := &Handler{serverNoAuth: noAuth}
	for _, op := range []struct {
		path   string
		handle http.HandlerFunc
	}{{"personal", h.handlePersonalDrive}, {"usage", h.handleDriveUsage}, {"files/search", h.handleDriveSearch}, {"missing-directories", h.handleDriveMissingDirectories}, {"files/list", h.handleDriveFileList}, {"files/folder-counts", h.handleDriveChildFolderCounts}, {"files/mkdir", h.handleDriveFileMkdir}, {"files/delete", h.handleDriveFileDelete}, {"files/upload", h.handleDriveFileUpload}, {"files/download", h.handleDriveFileDownload}} {
		for _, c := range []struct {
			name, origin, body, code string
			status                   int
		}{
			{"foreign origin", "http://example.org", "{}", "unauthorized", http.StatusUnauthorized},
			{"signed out", "http://localhost", `{}`, "drive_login_required", http.StatusUnauthorized},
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
				var result struct{ Error struct{ Code string } }
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Error.Code != c.code {
					t.Fatalf("got %s, want error code %s", w.Body.String(), c.code)
				}
			})
		}
	}
}

func TestDriveRequestsShareOAuthRefresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const site = "https://drive.example.org"
	svc := auth.Default()
	previous := svc.HTTPClient
	t.Cleanup(func() { svc.HTTPClient = previous })
	err := svc.Store.Save(auth.Record{
		Account: auth.Account{LoginMethod: auth.LoginMethodOAuth, BaseURL: site, OpenCSGBaseURL: site, UserID: "alice", UserUUID: "uuid-alice"},
		Tokens:  auth.Tokens{AccessToken: "expired"},
		OAuth: &auth.OAuthSession{
			ID: "grant", Issuer: site, ClientID: "claw",
			TokenEndpoint: site + "/token", RevocationEndpoint: site + "/revoke",
			RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(-time.Minute),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	api := (&Handler{workspace: openDriveWorkspace{root: root}}).Routes()
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Origin", "http://localhost")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		return w
	}

	// A temporary outage must leave the grant available for the next poll.
	svc.HTTPClient = &http.Client{Transport: failingTransport{}}
	if w := post("usage", `{"drive_id":"saved-resource"}`); w.Code != http.StatusBadGateway {
		t.Fatalf("usage during OAuth outage returned %d: %s", w.Code, w.Body)
	}

	var refreshes atomic.Int32
	svc.HTTPClient = &http.Client{Transport: oauthAPITransport(func(r *http.Request) string {
		refreshes.Add(1)
		if r.URL.String() != site+"/token" || r.PostFormValue("refresh_token") != "old-refresh" {
			t.Error("unexpected OAuth refresh request")
		}
		return `{"token_type":"Bearer","access_token":"renewed","refresh_token":"new-refresh","expires_in":1800}`
	})}
	var requests sync.WaitGroup
	for path, body := range map[string]string{"files/list": `{"drive_id":"saved-resource"}`, "personal": "{}"} {
		requests.Go(func() {
			if w := post(path, body); w.Code != http.StatusOK {
				t.Errorf("%s returned %d: %s", path, w.Code, w.Body)
			}
		})
	}
	requests.Wait()
	if n := refreshes.Load(); n != 1 {
		t.Fatalf("got %d OAuth refreshes, want 1", n)
	}
}

func TestDriveAccessIndependentOfNoAuth(t *testing.T) {
	t.Setenv("CSGCLAW_NAME", "")
	t.Setenv("CSGHUB_USER_UUID", "")
	signInDriveTestAccount(t)
	testDriveAuthModes(t, func(t *testing.T, noAuth bool) {
		h := &Handler{serverNoAuth: noAuth, serverAccessToken: "test-server", desktopSessionToken: "test-desktop"}
		api := h.Routes()
		for _, tc := range []struct {
			name, token string
			local       bool
			want        int
		}{
			{"local browser", "", true, 200},
			{"desktop", "Bearer test-desktop", true, 200},
			{"remote management", "Bearer test-server", false, 200},
			{"remote desktop credential", "Bearer test-desktop", false, 401},
			{"remote missing credential", "", false, 401},
			{"remote invalid credential", "Bearer stale", false, 401},
			{"local invalid credential", "Bearer stale", true, 401},
			{"scoped agent", "Bearer agent.test", true, 401},
		} {
			t.Run(tc.name, func(t *testing.T) {
				origin := "https://assistant.example"
				if tc.local {
					origin = "http://localhost"
				}
				req := httptest.NewRequest(http.MethodPost, origin+"/api/v1/local/drive/personal", strings.NewReader("{}"))
				if tc.local {
					req.RemoteAddr = "127.0.0.1:1234"
				}
				req.Header.Set("Origin", origin)
				req.Header.Set("Authorization", tc.token)
				w := httptest.NewRecorder()
				api.ServeHTTP(w, req)
				if w.Code != tc.want {
					t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body.String())
				}
			})
		}
	})
}

func TestHostedDriveIndependentOfNoAuth(t *testing.T) {
	signInDriveTestAccount(t)
	t.Setenv("CSGCLAW_NAME", "personal-workspace")
	testDriveAuthModes(t, func(t *testing.T, noAuth bool) {
		api := (&Handler{serverNoAuth: noAuth, serverAccessToken: "test-server"}).Routes()
		for _, tc := range []struct {
			owner, token, site string
			want               int
		}{
			{"uuid-alice", "Bearer gateway", "same-origin", 200},
			{"uuid-alice", "", "same-origin", 200},
			{"uuid-alice", "Bearer agent.test", "same-origin", 401},
			{"uuid-alice", "Bearer gateway", "cross-site", 401},
			{"uuid-bob", "Bearer gateway", "same-origin", 403},
		} {
			t.Setenv("CSGHUB_USER_UUID", tc.owner)
			r := httptest.NewRequest(http.MethodPost, "http://instance.internal/api/v1/local/drive/personal", strings.NewReader("{}"))
			r.Header.Set("Authorization", tc.token)
			r.Header.Set("Origin", "https://gateway.example")
			r.Header.Set("Sec-Fetch-Site", tc.site)
			w := httptest.NewRecorder()
			api.ServeHTTP(w, r)
			if w.Code != tc.want || (tc.want == 403 && !strings.Contains(w.Body.String(), "drive_access_denied")) {
				t.Fatalf("owner %s, site %s: got %d, want %d: %s", tc.owner, tc.site, w.Code, tc.want, w.Body)
			}
		}
	})
}

func TestDriveFileAPI(t *testing.T) {
	testDriveAuthModes(t, testDriveFileAPI)
}

func testDriveFileAPI(t *testing.T, noAuth bool) {
	signInDriveTestAccount(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := &Handler{serverNoAuth: noAuth, workspace: openDriveWorkspace{root: root, mounted: true}}
	api := h.Routes()
	post := func(route, body string, status int) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/"+route, strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		request.Header.Set("Origin", "http://localhost")
		request.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(route, "files/upload") {
			request.Header.Set("Content-Type", "application/octet-stream")
		}
		response := httptest.NewRecorder()
		api.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", route, response.Code, status, response.Body.String())
		}
		if (status == 201 || status == 204) && response.Body.Len() != 0 {
			t.Fatalf("%s: unexpected response body", route)
		}
		return strings.TrimSpace(response.Body.String())
	}

	const folder = `{"drive_id":"saved-resource","path":"Reports"}`
	if got := post("files/list", `{"drive_id":"saved-resource"}`, 200); got != `{"entries":[]}` {
		t.Fatalf("empty root: %s", got)
	}
	post("files/mkdir", folder, 201)
	post("files/mkdir", `{"drive_id":"saved-resource","path":"Reports/June"}`, 201)
	post("files/upload?drive_id=saved-resource&path=Reports%2Fempty.txt", "", 201)

	var listing struct{ Entries []map[string]any }
	if err := json.Unmarshal([]byte(post("files/list", folder, 200)), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 2 {
		t.Fatalf("entries: %v", listing.Entries)
	}
	for _, item := range listing.Entries {
		_, err := time.Parse(time.RFC3339Nano, fmt.Sprint(item["modified_at"]))
		if err != nil || item["mime_type"] == "" {
			t.Fatalf("metadata: %v", item)
		}
		switch item["path"] {
		case "Reports/June":
			if len(item) != 5 || item["name"] != "June" || item["is_dir"] != true {
				t.Fatalf("directory: %v", item)
			}
			if _, ok := item["size_bytes"]; ok {
				t.Fatalf("unexpected directory size: %v", item)
			}
		case "Reports/empty.txt":
			if len(item) != 6 || item["name"] != "empty.txt" || item["is_dir"] != false || item["size_bytes"] != float64(0) {
				t.Fatalf("file: %v", item)
			}
		default:
			t.Fatalf("unexpected entry: %v", item)
		}
	}
	if got := post("files/folder-counts", `{"drive_id":"saved-resource","require_mount":true}`, 200); got != `{"folder_counts":{"Reports":1}}` {
		t.Fatalf("counts: %s", got)
	}
	if got := post("missing-directories", `{"drive_id":"saved-resource","paths":["Reports/June","Reports/May"]}`, 200); got != `{"missing_paths":["Reports/May"]}` {
		t.Fatalf("missing: %s", got)
	}
	if got := post("missing-directories", `{"drive_id":"saved-resource","paths":[]}`, 200); got != `{"missing_paths":[]}` {
		t.Fatalf("empty missing paths: %s", got)
	}
	post("files/delete", `{"drive_id":"saved-resource","path":"Reports/empty.txt","is_dir":false}`, 204)
	post("files/delete", `{"drive_id":"saved-resource","path":"Reports","is_dir":true}`, 204)
	post("files/delete", `{"drive_id":"saved-resource","path":"Reports","is_dir":true}`, 204)

	for _, tc := range []struct{ route, body string }{
		{"files/search", `{"drive_id":"other","query":"report"}`},
		{"usage", `{"drive_id":"other"}`},
	} {
		var result struct{ Error struct{ Code string } }
		if err := json.Unmarshal([]byte(post(tc.route, tc.body, 403)), &result); err != nil || result.Error.Code != "drive_account_changed" {
			t.Fatalf("%s: expected drive_account_changed, got %+v (%v)", tc.route, result, err)
		}
	}

	for _, tc := range []struct{ route, body string }{
		{"files/list", `{"resource":"saved-resource"}`}, {"files/list", `{}`},
		{"files/search", `{"query":"report"}`}, {"usage", `{"path":""}`},
		{"files/delete", folder}, {"missing-directories", `{"drive_id":"saved-resource"}`},
		{"files/upload?path=file", ""}, {"files/upload?drive_id=saved-resource", ""},
		{"personal", "null"}, {"personal", "{} {}"},
	} {
		var result struct{ Error struct{ Code string } }
		if err := json.Unmarshal([]byte(post(tc.route, tc.body, 400)), &result); err != nil || result.Error.Code == "" {
			t.Fatalf("%s: expected a coded error, got %+v (%v)", tc.route, result, err)
		}
	}
}

func TestDriveEndpointErrorIsActionable(t *testing.T) {
	for _, err := range []error{driveworkspace.ErrEndpointUnavailable, errors.Join(driveworkspace.ErrMountUnavailable, driveworkspace.ErrEndpointUnavailable)} {
		w := httptest.NewRecorder()
		driveFileError(w, err)
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `"code":"drive_endpoint_unavailable"`) {
			t.Fatalf("expected endpoint unavailable response, got %d %s", w.Code, w.Body.String())
		}
	}
}

func TestPersonalDriveReportsMountStatus(t *testing.T) {
	signInDriveTestAccount(t)
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, tc := range []struct {
		root   *os.Root
		status string
	}{{nil, "not_mounted"}, {root, "mounted"}} {
		h := &Handler{serverNoAuth: true, workspace: openDriveWorkspace{root: tc.root, resource: drive.ID, mounted: tc.root != nil}}
		r := httptest.NewRequest(http.MethodPost, "http://localhost/", strings.NewReader("{}"))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Origin", "http://localhost")
		w := httptest.NewRecorder()
		h.handlePersonalDrive(w, r)
		var out struct {
			Status string `json:"mount_status"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || out.Status != tc.status {
			t.Fatalf("expected mount status %s, got %d %s", tc.status, w.Code, w.Body.String())
		}
	}
}
