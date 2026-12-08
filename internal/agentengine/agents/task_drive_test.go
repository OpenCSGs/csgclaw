package agents

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/driveworkspace"
)

func TestMountedTaskDirectory(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "Project", "docs")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "note.txt")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, want string
		err        error
	}{
		{"", root, nil}, {root, root, nil}, {folder, folder, nil}, {filepath.Dir(root), "", driveworkspace.ErrFilePath},
		{file, "", driveworkspace.ErrFileMissing}, {filepath.Join(root, "missing"), "", driveworkspace.ErrFileMissing},
	} {
		got, err := mountedTaskDirectory(root, tc.path)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%q: got %q, %v", tc.path, got, err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err == nil {
		if _, err := mountedTaskDirectory(root, filepath.Join(root, "outside")); err == nil {
			t.Error("accepted external directory")
		}
	}
}
