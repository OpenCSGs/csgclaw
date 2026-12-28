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
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"

	"csgclaw/internal/driveworkspace"
)

func TestDriveFileContent(t *testing.T) {
	testDriveAuthModes(t, testDriveFileContent)
}

func testDriveFileContent(t *testing.T, noAuth bool) {
	signInDriveTestAccount(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const dir, name, body = "Design", "图 +100%#.html", "<h1>preview</h1>"
	if err := root.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(dir+"/"+name, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	api := (&Handler{serverNoAuth: noAuth, serverAccessToken: "test-server", workspace: openDriveWorkspace{root: root, mounted: true}}).Routes()
	request := func(method, path, token, byteRange string) *httptest.ResponseRecorder {
		query := url.Values{"drive_id": {"saved-resource"}, "path": {path}}
		req := httptest.NewRequest(method, "http://localhost/api/v1/local/drive/files/content?"+query.Encode(), nil)
		req.Header.Set("Authorization", token)
		req.Header.Set("Range", byteRange)
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		return res
	}
	const token = "Bearer test-server"
	res := request(http.MethodGet, dir+"/"+name, token, "")
	header := res.Header()
	disposition, params, err := mime.ParseMediaType(header.Get("Content-Disposition"))
	if res.Code != http.StatusOK || res.Body.String() != body || err != nil || disposition != "attachment" || params["filename"] != name ||
		!strings.HasPrefix(header.Get("Content-Type"), "text/html") || !strings.Contains(header.Get("Content-Security-Policy"), "sandbox") ||
		header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("file content: %d %v %q", res.Code, header, res.Body.String())
	}
	res = request(http.MethodGet, dir+"/"+name, token, "bytes=4-10")
	if res.Code != http.StatusPartialContent || res.Body.String() != "preview" || res.Header().Get("Content-Range") != "bytes 4-10/16" {
		t.Fatalf("range: %d %v %q", res.Code, res.Header(), res.Body.String())
	}
	res = request(http.MethodHead, dir+"/"+name, token, "")
	if res.Code != http.StatusOK || res.Body.Len() != 0 || res.Header().Get("Content-Length") != "16" {
		t.Fatalf("metadata: %d %v %q", res.Code, res.Header(), res.Body.String())
	}
	for _, tc := range []struct {
		path, token string
		status      int
	}{
		{dir + "/" + name, "", http.StatusUnauthorized},
		{dir + "/" + name, "Bearer agent.test", http.StatusUnauthorized},
		{"../outside", token, http.StatusBadRequest},
		{"", token, http.StatusBadRequest},
		{dir, token, http.StatusConflict},
		{dir + "/missing", token, http.StatusNotFound},
	} {
		res := request(http.MethodGet, tc.path, tc.token, "")
		if res.Code != tc.status || res.Header().Get("Content-Disposition") != "" {
			t.Errorf("request %q: %d %v", tc.path, res.Code, res.Header())
		}
	}
}

func TestDriveSelectionDownload(t *testing.T) {
	testDriveAuthModes(t, testDriveSelectionDownload)
}

func testDriveSelectionDownload(t *testing.T, noAuth bool) {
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
	api := (&Handler{serverNoAuth: noAuth, workspace: openDriveWorkspace{root: root, mounted: true}}).Routes()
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

func TestDriveDownloadSessionAccess(t *testing.T) {
	signInDriveTestAccount(t)
	handler := (&Handler{serverAccessToken: "test-server"}).Routes()
	for _, tc := range []struct {
		op, body, byteRange string
		auth                bool
		want                int
	}{
		{"start", "{}", "", false, 401}, {"part", "", "bytes=0-9", false, 401}, {"cancel", "", "", false, 401},
		{"start", `{"path":"../file","is_dir":false}`, "", true, 400}, {"start", `{"path":"project/file","is_dir":false}`, "", true, 403},
		{"part", "", "bytes=0-9999999", true, 416}, {"part", "", "bytes=0-1,5-8", true, 416},
		{"part", "", "bytes=0-1", true, 403}, {"prepare", "", "", true, 403}, {"cancel", "", "", true, 403},
	} {
		method := http.MethodPost
		if tc.op == "part" {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, "http://localhost/api/v1/local/drive/files/downloads/0123456789abcdef0123456789abcdef/"+tc.op+"?drive_id=other", strings.NewReader(tc.body))
		if tc.auth {
			req.Header.Set("Authorization", "Bearer test-server")
		}
		req.Header.Set("Range", tc.byteRange)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s (%s) authorized=%v got %d want %d", tc.op, tc.byteRange, tc.auth, rec.Code, tc.want)
		}
	}
}

func TestDriveDownloadSessionPrefersMount(t *testing.T) {
	signInDriveTestAccount(t)
	session, err := driveworkspace.CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("local.bin", []byte("mounted"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&Handler{serverAccessToken: "test-server", workspace: openDriveWorkspace{root: root, mounted: true, resource: session.DriveID()}}).Routes()
	request := func(op, version string, want int) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodPost
		body := ""
		if op == "part" {
			method = http.MethodGet
		}
		if op == "start" {
			body = `{"path":"local.bin","is_dir":false}`
		}
		req := httptest.NewRequest(method, "http://localhost/api/v1/local/drive/files/downloads/0123456789abcdef0123456789abcdef/"+op+"?drive_id="+session.DriveID(), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-server")
		req.Header.Set("Range", "bytes=2-5")
		req.Header.Set("If-Match", version)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s: %d %s", op, res.Code, res.Body)
		}
		return res
	}
	var state driveworkspace.DownloadProgress
	if err := json.Unmarshal(request("start", "", 200).Body.Bytes(), &state); err != nil || state.Size != 7 || state.Version == "" {
		t.Fatal(err, state)
	}
	version := `"` + state.Version + `"`
	request("part", "", 409)
	res := request("part", version, 206)
	if res.Body.String() != "unte" || res.Header().Get("Content-Range") != "bytes 2-5/7" || res.Header().Get("ETag") != version {
		t.Fatal(res.Body, res.Header())
	}
	if err := root.WriteFile("local.bin", []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	request("part", version, 409)
	request("cancel", version, 200)
	request("part", version, 410)
}
