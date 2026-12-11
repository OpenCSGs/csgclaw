package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDriveOperationsRequireLocalManagementAndLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	h := new(Handler)
	for _, op := range []struct {
		path   string
		handle http.HandlerFunc
	}{{"personal", h.handlePersonalDrive}, {"usage", h.handleDriveUsage}, {"files/search", h.handleDriveSearch}, {"missing-directories", h.handleDriveMissingDirectories}, {"files/list", h.handleDriveFileList}, {"files/folder-counts", h.handleDriveChildFolderCounts}, {"files/mkdir", h.handleDriveFileMkdir}, {"files/delete", h.handleDriveFileDelete}, {"files/upload", h.handleDriveFileUpload}} {
		for _, c := range []struct {
			name, origin, body string
			status             int
		}{
			{"foreign origin", "http://example.org", "{}", http.StatusUnauthorized},
			{"signed out", "http://localhost", `{}`, http.StatusUnauthorized},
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
			})
		}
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
