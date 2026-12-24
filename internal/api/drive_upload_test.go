package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDriveUploadConflicts(t *testing.T) {
	signInDriveTestAccount(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	api := (&Handler{serverAccessToken: "test-server", workspace: openDriveWorkspace{root: root, mounted: true}}).Routes()
	upload := func(name, body, conflict string, want int) string {
		t.Helper()
		query := url.Values{"drive_id": {"saved-resource"}, "path": {name}}
		if conflict != "" {
			query.Set("conflict", conflict)
		}
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/files/upload?"+query.Encode(), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-server")
		res := httptest.NewRecorder()
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		api.ServeHTTP(res, req.WithContext(ctx))
		if res.Code != want {
			t.Fatalf("upload %q with %q: got %d, want %d: %s", name, conflict, res.Code, want, res.Body.String())
		}
		if want == http.StatusCreated && conflict == "rename" {
			var result struct{ Name string }
			if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			return result.Name
		}
		return res.Body.String()
	}
	check := func(name, want string) {
		t.Helper()
		if data, err := root.ReadFile(name); err != nil || string(data) != want {
			t.Fatalf("%s: got %q, %v, want %q", name, data, err, want)
		}
	}
	const file = "folder/图 + 6.png"
	upload(file, "old", "", 201)
	if body := upload(file, "other", "", 409); !strings.Contains(body, "drive_file_exists") {
		t.Fatal(body)
	}
	upload(file, "other", "invalid", 400)
	for _, conflict := range []string{"", "overwrite"} {
		if body := upload("folder", "other", conflict, 409); !strings.Contains(body, "drive_upload_folder_exists") {
			t.Fatal(body)
		}
	}
	upload("../outside", "other", "overwrite", 400)
	upload("folder/图 + 6 (1).png", "existing", "", 201)
	if name := upload(file, "copy", "rename", 201); name != "图 + 6 (2).png" {
		t.Fatal(name)
	}
	check(file, "old")
	check("folder/图 + 6 (1).png", "existing")
	check("folder/图 + 6 (2).png", "copy")
	upload(file, "new", "overwrite", 201)
	check(file, "new")
	for _, action := range []string{"", "overwrite", "rename"} {
		body := upload(file+"/sub/child.txt", "payload", action, 409)
		if !strings.Contains(body, "drive_upload_parent_file") || !strings.Contains(body, `"file_path":"folder/图 + 6.png"`) {
			t.Fatalf("wrong parent conflict for %q: %s", action, body)
		}
		check(file, "new")
	}
	mkdir := func(name string, allowExisting bool, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"drive_id": "saved-resource", "path": name, "exist_ok": allowExisting})
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/files/mkdir", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer test-server")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("mkdir %q: %d %s", name, rec.Code, rec.Body)
		}
	}
	mkdir("nested/empty", true, 201)
	mkdir("nested/empty", true, 201)
	mkdir("nested/empty", false, 409)
	mkdir(file+"/empty", true, 409)
	mkdir(file, true, 409)
	check(file, "new")
	upload(".env", "old", "", 201)
	if name := upload(".env", "copy", "rename", 201); name != ".env (1)" {
		t.Fatal(name)
	}
}

func TestMultipartDriveAccess(t *testing.T) {
	signInDriveTestAccount(t)
	handler := (&Handler{serverAccessToken: "test-server"}).Routes()
	for _, tc := range []struct {
		action, body string
		authorized   bool
		want         int
	}{
		{"start", "{}", false, 401}, {"part", "data", false, 401}, {"complete", "", false, 401}, {"cancel", "", false, 401},
		{"start", `{"path":"project/video.bin","source":"/local/file"}`, true, 400},
		{"part", "data", true, 403}, {"complete", "", true, 403}, {"cancel", "", true, 403},
		{"unknown", "", true, 400},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/files/uploads/0123456789abcdef0123456789abcdef/"+tc.action+"?drive_id=unrelated", strings.NewReader(tc.body))
		if tc.authorized {
			req.Header.Set("Authorization", "Bearer test-server")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("action %s, authorized %t, got %d expected %d", tc.action, tc.authorized, rec.Code, tc.want)
		}
	}
}
