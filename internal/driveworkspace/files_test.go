package driveworkspace

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	serveDriveInfo(t, "http://"+addr)
	ctx := t.Context()
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.OpenFiles(ctx, session.DriveID()+"other"); !errors.Is(err, ErrAccountChanged) {
		t.Fatal(err)
	}
	f, err := session.OpenFiles(ctx, session.DriveID())
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Mkdir(ctx, "Project"); err != nil {
		t.Fatal(err)
	}
	created := time.Now().Truncate(time.Second)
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
	if err := f.EnsureDirectory(ctx, "Project/docs"); err != nil {
		t.Fatal(err)
	}
	if err := f.EnsureDirectory(ctx, "Project/docs/a.txt/nested"); !errors.Is(err, ErrUploadParentFile) {
		t.Errorf("file as upload parent: %v", err)
	}
	var downloaded bytes.Buffer
	if _, _, err = WriteDownload(ctx, f, "Project/docs", []DownloadEntry{{Name: "a.txt"}}, &downloaded); err != nil || downloaded.String() != "sample" {
		t.Fatalf("remote download: %q, %v", downloaded.Bytes(), err)
	}
	if _, _, err = WriteDownload(ctx, f, "Project/docs", []DownloadEntry{{Name: "missing"}}, io.Discard); !errors.Is(err, ErrFileMissing) {
		t.Fatalf("missing remote download: %v", err)
	}
	for _, tc := range []struct {
		selected DownloadEntry
		want     error
	}{
		{DownloadEntry{Name: "docs", IsDir: true}, nil},
		{DownloadEntry{Name: "docs", IsDir: false}, ErrDownloadTypeChanged},
		{DownloadEntry{Name: "docs/a.txt", IsDir: false}, ErrFilePath},
		{DownloadEntry{Name: "gone", IsDir: true}, ErrFileMissing},
	} {
		_, _, err := WriteDownload(ctx, f, "Project", []DownloadEntry{tc.selected}, io.Discard)
		if !errors.Is(err, tc.want) {
			t.Errorf("remote selection %+v: got %v, want %v", tc.selected, err, tc.want)
		}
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
	if err := f.Delete(ctx, "folder-upload", false); !errors.Is(err, ErrFilePath) {
		t.Fatalf("delete directory as file: %v", err)
	}
	if err := f.Delete(ctx, "Project/docs/a.txt", true); !errors.Is(err, ErrFilePath) {
		t.Fatalf("delete file as directory: %v", err)
	}
	if err := f.Mkdir(ctx, "Project/.private"); err != nil {
		t.Fatal(err)
	}
	counts, err := f.ChildFolderCounts(ctx, "", false)
	if err != nil || counts["Project"] != 2 {
		t.Fatalf("all project folders: %v, %v", counts, err)
	}
	counts, err = f.ChildFolderCounts(ctx, "", true)
	if err != nil || len(counts) != 2 || counts["Project"] != 1 || counts["folder-upload"] != 1 {
		t.Fatalf("root subfolder counts: %v, %v", counts, err)
	}
	if err := f.Delete(ctx, "Project/.private", true); err != nil {
		t.Fatal(err)
	}
	counts, err = f.ChildFolderCounts(ctx, "Project", false)
	if err != nil || len(counts) != 0 {
		t.Fatalf("project subfolder counts: %v, %v", counts, err)
	}
	var cache UsageCache
	defer cache.Close()
	usage, err := cache.Read(f, "", false)
	if err != nil || usage.Status != "calculating" || usage.UsedBytes != nil || usage.QuotaBytes == nil || *usage.QuotaBytes != 256 {
		t.Fatalf("initial usage: %+v, %v", usage, err)
	}
	waitForScan := func(files *Files, dir string, usage Usage) Usage {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); usage.Status == "calculating" && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
			var err error
			usage, err = cache.Read(files, dir, false)
			if err != nil {
				t.Fatal(err)
			}
		}
		return usage
	}
	usage = waitForScan(f, "Project", usage)
	if usage.Status != "ready" || usage.UsedBytes == nil || *usage.UsedBytes != 12 || usage.DirectoryBytes["docs"] != 6 {
		t.Fatalf("remote directory usage: %+v", usage)
	}
	f.DirectoryTimes = cache.DirectoryTimes(session)
	entries, err = f.List(ctx, "Project")
	if err != nil || len(entries) != 1 || entries[0].Name != "docs" || !entries[0].IsDir || entries[0].ModTime.Before(created) {
		t.Fatalf("remote directory timestamp: %+v, %v", entries, err)
	}
	rootUsage, err := cache.Read(f, "", false)
	if err != nil || usage.CalculatedAt == nil || rootUsage.CalculatedAt != usage.CalculatedAt || rootUsage.DirectoryBytes["folder-upload"] != 6 {
		t.Fatalf("cached root usage: %+v, %v", rootUsage, err)
	}
	if err = f.Upload(ctx, "folder-upload/deep/second.txt", source); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(usage.CalculatedAt.Add(3 * time.Second)))
	usage, err = cache.Read(f, "", false)
	if err != nil || usage.Status != "calculating" || usage.CalculatedAt != rootUsage.CalculatedAt {
		t.Fatalf("scheduled usage scan: %+v, %v", usage, err)
	}
	usage = waitForScan(f, "", usage)
	if usage.Status != "ready" || usage.UsedBytes == nil || *usage.UsedBytes != 18 || usage.DirectoryBytes["folder-upload"] != 12 {
		t.Fatalf("updated root usage: %+v", usage)
	}
	offline := *f
	offline.account.Region = "changed-region" // No longer eligible for the stored credentials.
	refresh, err := cache.Read(&offline, "", true)
	if err != nil || refresh.Status != "calculating" || refresh.CalculatedAt != usage.CalculatedAt {
		t.Fatal(refresh, err)
	}
	refresh = waitForScan(&offline, "", refresh)
	if refresh.Status != "unavailable" || refresh.CalculatedAt != usage.CalculatedAt || *refresh.UsedBytes != *usage.UsedBytes {
		t.Fatalf("lost previous usage on failure: %+v", refresh)
	}
	offline.account.owner = "another account"
	switched, err := cache.Read(&offline, "", false)
	if err != nil || switched.UsedBytes != nil || switched.DirectoryBytes != nil {
		t.Fatal(switched, err)
	}
	if _, err = UploadWithConflict(ctx, f, "Project/docs", strings.NewReader("data"), 4, "overwrite"); !errors.Is(err, ErrUploadFolderExists) {
		t.Fatalf("overwrite directory: %v", err)
	}
	if _, err = UploadWithConflict(ctx, f, "Project/docs/a.txt", strings.NewReader("edited"), 6, "overwrite"); err != nil {
		t.Fatal(err)
	}
	waitTestFile(t, filepath.Join(host, testBucket, "Project/docs/a.txt"), "edited")
	saved, err := UploadWithConflict(ctx, f, "folder-upload/deep/note.txt", strings.NewReader("copy"), 4, "rename")
	if err != nil || saved != "folder-upload/deep/note (1).txt" {
		t.Fatalf("rename: %s, %v", saved, err)
	}
	waitTestFile(t, filepath.Join(host, testBucket, saved), "copy")
	if err = f.Delete(ctx, "Project/docs/a.txt", false); err != nil {
		t.Fatal(err)
	}
	if entries, err := f.List(ctx, "Project/docs"); err != nil || len(entries) != 0 {
		t.Fatalf("delete file: %v, %v", entries, err)
	}
	if err = f.Delete(ctx, "folder-upload", true); err != nil {
		t.Fatal(err)
	}
	if entries, err := f.List(ctx, ""); err != nil || len(entries) != 1 || entries[0].Name != "Project" {
		t.Fatalf("recursive delete: %v, %v", entries, err)
	}
	if err = f.Mkdir(ctx, "../outside"); !errors.Is(err, ErrFilePath) {
		t.Fatal(err)
	}
	if err := f.EnsureDirectory(ctx, "docs"); err != nil {
		t.Fatal(err)
	}
	for name, body := range sidecarFiles() {
		if err := os.WriteFile(source, body, 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.Upload(ctx, "docs/"+name, source); err != nil {
			t.Fatal(err)
		}
	}
	checkSidecarDownload(t, f)

}

func TestDeleteRejectsInvalidDrivePaths(t *testing.T) {
	for _, rel := range []string{"", ".", "..", "/", "../other", "Project/..", "Project/../other", "Project//docs", "Project\\docs"} {
		if err := (&Files{}).Delete(t.Context(), rel, true); !errors.Is(err, ErrFilePath) {
			t.Errorf("Delete(%q): got %v, want ErrFilePath", rel, err)
		}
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
