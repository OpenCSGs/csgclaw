package driveworkspace

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestCloudFilesAgainstS3(t *testing.T) {
	if _, err := executable(); err != nil {
		t.Skip("requires rclone")
	}
	login(t, "alice")
	host := t.TempDir()
	if err := os.Mkdir(filepath.Join(host, testBucket), 0700); err != nil {
		t.Fatal(err)
	}
	addr := serveTestS3(t, host)
	testDriveService(t, "http://"+addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-session" || r.URL.RawQuery != "user_uuid="+testUserUUID {
			t.Error("incorrect IAM account")
		}
		fmt.Fprintf(w, `{"user_uuid":"%s","bucket":"%s","sts_credentials":{"access_key_id":"test-key","secret_access_key":"test-secret","session_token":"test-token","expiration":"2099-01-01T00:00:00Z"}}`, testUserUUID, testBucket)
	}))
	ctx := t.Context()
	personal, err := PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFiles(ctx, personal.ID+"other"); !errors.Is(err, ErrAccountChanged) {
		t.Fatal(err)
	}
	f, err := OpenFiles(ctx, personal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Mkdir(ctx, "Project"); err != nil {
		t.Fatal(err)
	}
	if err = f.Mkdir(ctx, "Project/docs"); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "source")
	if err = os.WriteFile(source, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = f.Upload(ctx, "Project/docs/a.txt", source); err != nil {
		t.Fatal(err)
	}
	if err = f.Upload(ctx, "Project/docs/a.txt", source); !errors.Is(err, ErrFileExists) {
		t.Fatal("duplicate upload", err)
	}
	if err = f.Upload(ctx, "Project/docs", source); !errors.Is(err, ErrFileExists) {
		t.Fatal("upload over directory", err)
	}
	if err = f.Mkdir(ctx, "Project/docs/a.txt"); !errors.Is(err, ErrFileExists) {
		t.Fatal("directory over file", err)
	}
	entries, err := f.List(ctx, "Project/docs")
	if err != nil || len(entries) != 1 || entries[0].Size != 6 {
		t.Fatal(entries, err)
	}
	if err = f.Upload(ctx, "folder-upload/deep/note.txt", source); err != nil {
		t.Fatalf("nested upload: %v", err)
	}
	counts, err := f.ChildFolderCounts(ctx, "")
	if err != nil || len(counts) != 2 || counts["Project"] != 1 || counts["folder-upload"] != 1 {
		t.Fatalf("root subfolder counts: %v, %v", counts, err)
	}
	counts, err = f.ChildFolderCounts(ctx, "Project")
	if err != nil || len(counts) != 0 {
		t.Fatalf("project subfolder counts: %v, %v", counts, err)
	}
	var data bytes.Buffer
	if err = f.Content(ctx, "Project/docs/a.txt", &data); err != nil || data.String() != "sample" {
		t.Fatal(data.String(), err)
	}
	data.Reset()
	if err = f.Archive(ctx, "", []string{"Project"}, &data); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := archive.Open("Project/docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	content, err := io.ReadAll(reader)
	if err != nil || string(content) != "sample" {
		t.Fatal(err)
	}
	if err = f.Mkdir(ctx, "../outside"); !errors.Is(err, ErrFilePath) {
		t.Fatal(err)
	}
}

func TestDecodeFileStat(t *testing.T) {
	for _, tc := range []struct {
		data string
		want error
	}{
		{"", ErrFileTransfer}, {"{", ErrFileTransfer}, {"[]", ErrFileTransfer},
		{"null", ErrFileMissing}, {`{"Name":"a.txt","IsDir":false}`, nil},
	} {
		if _, err := decodeFileStat([]byte(tc.data)); !errors.Is(err, tc.want) {
			t.Errorf("stat %q: got %v, want %v", tc.data, err, tc.want)
		}
	}
}
