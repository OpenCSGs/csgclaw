package driveworkspace

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRemoteDownload(t *testing.T) {
	binary, err := executable()
	if err != nil {
		t.Skip("requires rclone")
	}
	login(t, "alice")
	host := t.TempDir()
	folder := filepath.Join(host, testBucket, "Batch")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Batch/": ""}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("note-%02d.txt", i)
		if i == 0 {
			name = "报告 +100% #.txt"
		}
		data := fmt.Sprintf("%05d", i)
		if err := os.WriteFile(filepath.Join(folder, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		want["Batch/"+name] = data
	}
	addr := serveTestS3(t, host)
	testDriveService(t, "http://"+addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"user_uuid":"%s","bucket":"%s","sts_credentials":{"access_key_id":"test-key","secret_access_key":"test-secret","session_token":"test-token","expiration":"2099-01-01T00:00:00Z"}}`, testUserUUID, testBucket)
	}))
	ctx := t.Context()
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	files, err := session.OpenFiles(ctx, session.DriveID())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("serves file content and ranges without a mount", func(t *testing.T) {
		const rel = "Batch/报告 +100% #.txt"
		for _, tc := range []struct {
			method, byteRange, body, contentRange string
			status                                int
		}{
			{http.MethodGet, "", "00000", "", http.StatusOK},
			{http.MethodGet, "bytes=1-3", "000", "bytes 1-3/5", http.StatusPartialContent},
			{http.MethodHead, "", "", "", http.StatusOK},
		} {
			req := httptest.NewRequest(tc.method, "/", nil)
			req.Header.Set("Range", tc.byteRange)
			res := httptest.NewRecorder()
			err := ServeFileContent(res, req, files, rel)
			if err != nil || res.Code != tc.status || res.Body.String() != tc.body || res.Header().Get("Content-Range") != tc.contentRange ||
				res.Header().Get("Accept-Ranges") != "bytes" || res.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s %q: %v, %d %v %q", tc.method, tc.byteRange, err, res.Code, res.Header(), res.Body.String())
			}
		}
		for path, want := range map[string]error{"Batch": ErrDownloadTypeChanged, "Batch/missing": ErrFileMissing} {
			res := httptest.NewRecorder()
			if err := ServeFileContent(res, httptest.NewRequest(http.MethodGet, "/", nil), files, path); !errors.Is(err, want) || res.Body.Len() != 0 {
				t.Fatalf("content %q: %v, %q", path, err, res.Body.String())
			}
		}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Range", "bytes=9-")
		res := httptest.NewRecorder()
		if err := ServeFileContent(res, req, files, rel); err != nil || res.Code != http.StatusRequestedRangeNotSatisfiable || res.Header().Get("Content-Range") != "bytes */5" {
			t.Fatalf("unsatisfiable range: %v, %d %v", err, res.Code, res.Header())
		}
	})
	t.Run("one process per archive", func(t *testing.T) {
		f := *files
		logfile := filepath.Join(t.TempDir(), "starts")
		if runtime.GOOS != "windows" {
			t.Setenv("CSGCLAW_TEST_RCLONE_BIN", binary)
			t.Setenv("CSGCLAW_TEST_RCLONE_STARTS", logfile)
			f.binary = filepath.Join(t.TempDir(), "count-rclone")
			const wrapper = "#!/bin/sh\nprintf '%s\\n' \"$1\" >> \"$CSGCLAW_TEST_RCLONE_STARTS\"\nexec \"$CSGCLAW_TEST_RCLONE_BIN\" \"$@\"\n"
			if err := os.WriteFile(f.binary, []byte(wrapper), 0700); err != nil {
				t.Fatal(err)
			}
		}
		var dst bytes.Buffer
		start := time.Now()
		name, _, err := WriteDownload(t.Context(), &f, "", []DownloadEntry{{Name: "Batch", IsDir: true}}, &dst)
		if err != nil || name != "Batch.zip" {
			t.Fatalf("download %q: %v", name, err)
		}
		t.Logf("archived 20 files in %v", time.Since(start))
		if runtime.GOOS != "windows" {
			starts, err := os.ReadFile(logfile)
			if err != nil || string(starts) != "rcd\n" {
				t.Fatalf("rclone invocations: %q, %v", starts, err)
			}
		}
		z, err := zip.NewReader(bytes.NewReader(dst.Bytes()), int64(dst.Len()))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, member := range z.File {
			r, err := member.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			got[member.Name] = string(data)
		}
		if len(z.File) != len(want) || !maps.Equal(got, want) {
			t.Fatalf("unexpected archive contents: %v", got)
		}
	})
	for _, tc := range []struct {
		name, entry string
		isDir       bool
		want        error
	}{
		{"file disappears", "note-01.txt", false, ErrFileMissing},
		{"file becomes a directory", "note-02.txt", false, ErrDownloadTypeChanged},
		{"directory becomes a file", "subfolder", true, ErrDownloadTypeChanged},
		{"account changes after enumeration", "note-03.txt", false, ErrFileTransfer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			child := "Batch/" + tc.entry
			if tc.isDir {
				if err := files.Mkdir(ctx, child); err != nil {
					t.Fatal(err)
				}
			}
			reader, closeSession, err := files.openDownload(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession()
			change := func(rel string) {
				if rel != child {
					return
				}
				if tc.want == ErrFileTransfer {
					login(t, "bob")
					return
				}
				if err := files.Delete(ctx, rel, tc.isDir); err != nil {
					t.Fatal(err)
				}
				if tc.want == ErrDownloadTypeChanged {
					if tc.isDir {
						err = files.Upload(ctx, rel, filepath.Join(folder, "note-19.txt"))
					} else {
						err = files.Mkdir(ctx, rel)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			source := changingDownloadSource{downloadReader: reader, beforeFile: change, beforeDirectory: change}
			name, _, err := writeDownload(ctx, source, "Batch", []DownloadEntry{{Name: "note-19.txt"}, {Name: tc.entry, IsDir: tc.isDir}}, io.Discard)
			var item *EntryError
			if name != "" || !errors.Is(err, tc.want) || !errors.As(err, &item) || item.Path != child {
				t.Fatalf("download %q: %v", name, err)
			}
		})
	}
}
