//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckUnusedFindsRunningImageButNotSibling(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(exe)
	if code := realMain([]string{"--check-unused", dir + "-other", dir}); code != exitPreflightFailed {
		t.Fatalf("active image was missed, code %d", code)
	}
	if code := realMain([]string{"--check-unused", dir + "-other"}); code != 0 {
		t.Fatalf("unrelated directory was blocked, code %d", code)
	}
}
