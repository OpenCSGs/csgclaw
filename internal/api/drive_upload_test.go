package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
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
		api.ServeHTTP(res, req)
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
	upload(".env", "old", "", 201)
	if name := upload(".env", "copy", "rename", 201); name != ".env (1)" {
		t.Fatal(name)
	}
}
