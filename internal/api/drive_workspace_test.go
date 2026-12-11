package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/auth"
)

func TestDriveOperationsRequireLocalManagementAndLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h := new(Handler)
	for _, op := range []struct {
		path   string
		handle http.HandlerFunc
	}{{"personal", h.handlePersonalDrive}, {"usage", h.handleDriveUsage}, {"files/search", h.handleDriveSearch}, {"missing-directories", h.handleDriveMissingDirectories}, {"files/list", h.handleDriveFileList}, {"files/folder-counts", h.handleDriveChildFolderCounts}, {"files/mkdir", h.handleDriveFileMkdir}, {"files/delete", h.handleDriveFileDelete}, {"files/upload", h.handleDriveFileUpload}, {"files/download", h.handleDriveFileDownload}} {
		for _, c := range []struct {
			name, origin, body, code string
			status                   int
		}{
			{"foreign origin", "http://example.org", "{}", "drive_access_denied", http.StatusUnauthorized},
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

func TestSharedAssistantDriveAccess(t *testing.T) {
	signInDriveTestAccount(t)
	t.Setenv("CSGCLAW_NAME", "")
	const socket = "/run/assistant/http.sock"
	const origin = "http://csgclaw.workspace.branch.localhost:18080"
	h := &Handler{sharedDriveSocket: socket, advertiseBaseURL: origin}
	for _, tc := range []struct {
		name, origin, host, site, authorization string
		listener                                net.Addr
		want                                    int
	}{
		{"assistant window", origin, "", "same-origin", "", &net.UnixAddr{Name: socket, Net: "unix"}, 200},
		{"TCP listener", origin, "", "same-origin", "", &net.TCPAddr{}, 401},
		{"other socket", origin, "", "same-origin", "", &net.UnixAddr{Name: "/other", Net: "unix"}, 401},
		{"other window", "http://another.localhost", "", "same-origin", "", &net.UnixAddr{Name: socket, Net: "unix"}, 401},
		{"other host", origin, "other.localhost", "same-origin", "", &net.UnixAddr{Name: socket, Net: "unix"}, 401},
		{"cross site", origin, "", "cross-site", "", &net.UnixAddr{Name: socket, Net: "unix"}, 401},
		{"agent credential", origin, "", "same-origin", "Bearer agent.test", &net.UnixAddr{Name: socket, Net: "unix"}, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, origin+"/api/v1/local/drive/personal", strings.NewReader("{}"))
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, tc.listener))
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("Authorization", tc.authorization)
			if tc.host != "" {
				req.Host = tc.host
			}
			w := httptest.NewRecorder()
			h.Routes().ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestDriveFileAPI(t *testing.T) {
	signInDriveTestAccount(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := &Handler{workspace: openDriveWorkspace{root: root, mounted: true}}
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

type driveHubTransport func(*http.Request) (*http.Response, error)

func (f driveHubTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHostedDriveUsesServerAccess(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CSGHUB_USER_TOKEN", "test-token")
	t.Setenv("CSGCLAW_NAME", "workspace-a")
	t.Setenv("CSGHUB_USER_UUID", "uuid-alice")
	calls := 0
	starting := true
	body := `{"total":1,"data":[{"content_id":"workspace-a","editable":true,"kind":"runtime","source":"platform","type":"csgclaw-workspace"}]}`
	code := http.StatusOK
	before := http.DefaultTransport
	http.DefaultTransport = driveHubTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "opencsg-stg.com" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("unexpected Hub host or credential")
		}
		response := body
		switch {
		case starting && r.URL.Path == "/hf/api/whoami-v2":
			response = `{"name":"alice"}`
		case starting && r.URL.Path == "/api/v1/user/alice":
			response = `{"data":{"username":"alice","uuid":"uuid-alice"}}`
		case !starting && r.URL.Path == "/api/v1/agent/instances" && r.URL.Query().Get("editable") == "true" && r.URL.Query().Get("type") == "csgclaw-workspace":
			calls++
		default:
			t.Fatalf("unexpected Hub request to %s", r.URL.Path)
		}
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = before })
	status, err := (auth.Service{}).EnsureTokenLogin(t.Context(), os.Getenv("CSGHUB_USER_TOKEN"), auth.Environment{CSGHubBaseURL: auth.StageCSGHubBaseURL})
	if err != nil || !status.Authenticated {
		t.Fatalf("provisioned token login: %v", err)
	}
	starting = false
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := &Handler{serverNoAuth: true, workspace: openDriveWorkspace{root: root}}
	routes := h.Routes()
	post := func(path, data, credential, caller string, status int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/local/drive/"+path, strings.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+credential)
		r.Header.Set("Origin", "https://gateway.example")
		r.Header.Set("X-CSGClaw-Caller-Agent", caller)
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", path, w.Code, status, w.Body.String())
		}
	}
	post("personal", "{}", "agent.worker", "", http.StatusUnauthorized)
	post("personal", "{}", "runner-credential", "worker", http.StatusUnauthorized)
	h.serverNoAuth = false
	post("personal", "{}", "runner-credential", "", http.StatusUnauthorized)
	h.serverNoAuth = true
	post("personal", "{}", "runner-credential", "", http.StatusOK)
	post("files/upload?drive_id=saved-resource&path=example.txt", "file content", "runner-credential", "", http.StatusCreated)
	post("files/list", `{"drive_id":"saved-resource"}`, "runner-credential", "", http.StatusOK)
	if content, err := root.ReadFile("example.txt"); err != nil || string(content) != "file content" {
		t.Fatalf("uploaded content = %q, error = %v", content, err)
	}
	if calls != 1 {
		t.Fatalf("got %d Hub requests across multiple Drive operations, want 1", calls)
	}
	t.Setenv("CSGHUB_USER_UUID", "another-owner")
	post("personal", "{}", "runner-credential", "", http.StatusForbidden)
	t.Setenv("CSGHUB_USER_UUID", "uuid-alice")
	t.Setenv("CSGCLAW_NAME", "shared-runtime")
	body = `{"total":1,"data":[{"content_id":"shared-runtime","editable":true,"kind":"runtime","source":"platform","type":"csgclaw"}]}`
	post("personal", "{}", "runner-credential", "", http.StatusForbidden)
	t.Setenv("CSGCLAW_NAME", "workspace-b")
	code = http.StatusServiceUnavailable
	post("personal", "{}", "runner-credential", "", http.StatusServiceUnavailable)
}
