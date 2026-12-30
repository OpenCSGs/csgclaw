package taskconfig

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateWorkspaceDir(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "project")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := ValidateWorkspaceDir("")
	if err != nil || got != "" {
		t.Fatalf("ValidateWorkspaceDir(\"\") = %q, %v", got, err)
	}
	got, err = ValidateWorkspaceDir(nested + string(os.PathSeparator))
	if err != nil || got != nested {
		t.Fatalf("ValidateWorkspaceDir(existing) = %q, %v, want %q", got, err, nested)
	}
	for _, path := range []string{"relative/path", file, filepath.Join(root, "missing")} {
		if _, err := ValidateWorkspaceDir(path); err == nil {
			t.Fatalf("ValidateWorkspaceDir(%q) succeeded, want error", path)
		}
	}
	if _, err := ValidateWorkspaceDir("relative/path"); err == nil || err.Error() != "working directory must be absolute" {
		t.Fatalf("relative path error = %v", err)
	}
	if _, err := ValidateWorkspaceDir(filepath.Join(root, "missing")); !errors.Is(err, ErrWorkingDirectoryUnavailable) {
		t.Fatalf("missing directory error = %v, want ErrWorkingDirectoryUnavailable", err)
	}
}
