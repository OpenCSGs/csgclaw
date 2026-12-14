package codex

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestManagerReplacementWhileInUse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// Omit FILE_SHARE_DELETE to model an editor preventing replacement.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{}
	replaceErr := r.writeInstructions(path, []byte("new"), true)
	if err := windows.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	if replaceErr == nil {
		t.Fatal("expected sharing violation")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatal("busy file changed")
	}
	if err := r.writeInstructions(path, []byte("new"), true); err != nil {
		t.Fatal(err)
	}
}
