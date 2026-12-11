package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCachedArtifactVerifiesAndReusesDownload(t *testing.T) {
	const name = "rclone.zip"
	const url = "https://downloads.rclone.org/" + name
	content := []byte("test release")
	want := fmt.Sprintf("%x", sha256.Sum256(content))
	mirror, cache := t.TempDir(), t.TempDir()
	t.Setenv("CSGCLAW_DRIVE_DOWNLOAD_DIR", mirror)
	source := filepath.Join(mirror, name)
	if err := os.WriteFile(source, content, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := cachedArtifact(cache, url, want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if got, err := cachedArtifact(cache, url, want); err != nil || got != file {
		t.Fatalf("offline cache hit: got %q, %v", got, err)
	}
	if err := os.WriteFile(file, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cachedArtifact(cache, url, want); err == nil {
		t.Fatal("accepted a damaged cached file")
	}
	if err := os.WriteFile(source, content, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cachedArtifact(cache, url, want); err != nil {
		t.Fatal(err)
	}
	if !matchesFile(file, want, false) {
		t.Fatal("cache was not repaired from the mirror")
	}
}

func TestCachedArtifactDiscardsInvalidDownload(t *testing.T) {
	mirror, cache := t.TempDir(), t.TempDir()
	t.Setenv("CSGCLAW_DRIVE_DOWNLOAD_DIR", mirror)
	if err := os.WriteFile(filepath.Join(mirror, "installer.msi"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte("complete")))
	if _, err := cachedArtifact(cache, "https://example.org/installer.msi", want); err == nil {
		t.Fatal("accepted an invalid download")
	}
	entries, err := os.ReadDir(cache)
	if err != nil || len(entries) != 0 {
		t.Fatalf("unexpected cache contents after failure: %v, %v", entries, err)
	}
}
