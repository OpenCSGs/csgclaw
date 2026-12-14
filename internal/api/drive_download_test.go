package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestDriveSelectionDownload(t *testing.T) {
	signInDriveTestAccount(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("Design/报告/empty", 0700); err != nil {
		t.Fatal(err)
	}
	const name = "进度 +100%.md"
	if err := root.WriteFile("Design/"+name, []byte("notes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("Design/报告/data", []byte{0, 255, 10}, 0600); err != nil {
		t.Fatal(err)
	}
	api := (&Handler{serverNoAuth: true, workspace: openDriveWorkspace{root: root, mounted: true}}).Routes()
	type selection struct {
		Name  string `json:"name"`
		IsDir bool   `json:"is_dir"`
	}
	tmpDir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, tmpDir)
	}
	post := func(entries any) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{"drive_id": "saved-resource", "path": "Design", "entries": entries})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/local/drive/files/download", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Origin", "http://localhost")
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		return res
	}
	for _, tc := range []struct {
		items    []selection
		filename string
		zipped   map[string]string
	}{
		{[]selection{{name, false}}, name, nil},
		{[]selection{{"报告", true}}, "报告.zip", map[string]string{"报告/": "", "报告/empty/": "", "报告/data": "\x00\xff\n"}},
		{[]selection{{"报告", true}, {name, false}}, "drive-download.zip", map[string]string{"报告/": "", "报告/empty/": "", "报告/data": "\x00\xff\n", name: "notes"}},
	} {
		res := post(tc.items)
		disposition, params, err := mime.ParseMediaType(res.Header().Get("Content-Disposition"))
		if res.Code != 200 || err != nil || disposition != "attachment" || params["filename"] != tc.filename {
			t.Fatalf("download %v: %d, %v, %v", tc.items, res.Code, res.Header(), err)
		}
		if tc.zipped == nil {
			if res.Body.String() != "notes" {
				t.Fatalf("single file: %q", res.Body.Bytes())
			}
			continue
		}
		z, err := zip.NewReader(bytes.NewReader(res.Body.Bytes()), int64(res.Body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		for _, item := range z.File {
			f, err := item.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(f)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			files[item.Name] = string(data)
		}
		if !maps.Equal(files, tc.zipped) || len(z.File) != len(tc.zipped) {
			t.Fatalf("archive contents: %v", files)
		}
	}
	for _, tc := range []struct {
		items  any
		status int
		code   string
		path   string
	}{
		{nil, 400, "drive_file_invalid_path", ""},
		{[]selection{{name, false}, {name, false}}, 400, "drive_file_invalid_path", ""},
		{[]selection{{"../other", false}}, 400, "drive_file_invalid_path", ""},
		{[]map[string]string{{"name": name}}, 400, "invalid_request", ""},
		{[]selection{{name, false}, {"missing", true}}, 404, "drive_file_missing", "Design/missing"},
		{[]selection{{name, true}}, 409, "drive_download_type_changed", "Design/" + name},
		{[]selection{{name, false}, {"报告", false}}, 409, "drive_download_type_changed", "Design/报告"},
	} {
		checkDownloadFailure(t, post(tc.items), tc.status, tc.code, tc.path)
	}
	if runtime.GOOS != "windows" {
		const unsupported = `Design/报告/empty/part\notes.txt`
		if err := root.WriteFile(unsupported, []byte("must not be omitted"), 0600); err != nil {
			t.Fatal(err)
		}
		checkDownloadFailure(t, post([]selection{{name, false}, {"报告", true}}), 400, "drive_download_unsupported_entry", unsupported)
		if err := root.Remove(unsupported); err != nil {
			t.Fatal(err)
		}
		if err := root.Symlink("../data", "Design/报告/empty/link"); err != nil {
			t.Fatal(err)
		}
		checkDownloadFailure(t, post([]selection{{"报告", true}}), 400, "drive_download_unsupported_entry", "Design/报告/empty/link")
		// Entries outside a selected subtree do not affect downloads.
		if res := post([]selection{{name, false}}); res.Code != 200 || res.Body.String() != "notes" {
			t.Fatalf("download of unaffected sibling: %d", res.Code)
		}
	}
	if files, err := os.ReadDir(tmpDir); err != nil || len(files) != 0 {
		t.Fatalf("temporary download files after requests: %v, %v", files, err)
	}
}

func checkDownloadFailure(t *testing.T, res *httptest.ResponseRecorder, status int, code, relativePath string) {
	t.Helper()
	var body struct {
		Error struct {
			Code     string
			FilePath string `json:"file_path"`
		}
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if res.Code != status || body.Error.Code != code || body.Error.FilePath != relativePath || !strings.Contains(res.Header().Get("Content-Type"), "json") || res.Header().Get("Content-Disposition") != "" {
		t.Fatalf("got %d %v %s, want %d %q %q", res.Code, res.Header(), res.Body.String(), status, code, relativePath)
	}
}
