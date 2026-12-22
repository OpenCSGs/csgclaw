package im

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestNTFSReplaceSharingViolation(t *testing.T) {
	s, path := newSessionFixture(t)
	file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
	req := DeliverMessageRequest{RoomID: "a", SenderID: AdminUserID, MessageID: "tail", Content: strings.Repeat("旧", 40000)}
	saved, err := s.DeliverMessage(req)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	req.Content = strings.Repeat("改", 40000)
	_, blocked := s.DeliverMessage(req)
	if err = windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(blocked, windows.ERROR_SHARING_VIOLATION) && !errors.Is(blocked, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("expected locked destination: %v", blocked)
	}
	checkRestarted(t, path, "first", saved.Content)
	if got := sessionContents(t, s, "a"); len(got) != 2 || got[1] != saved.Content {
		t.Fatal("uncommitted edit published")
	}
	if _, err = s.DeliverMessage(req); err != nil {
		t.Fatal(err)
	}
	checkRestarted(t, path, "first", req.Content)
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".session-*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("temp files: %d", len(matches))
	}
	t.Log("NTFS refused rename, prior blob and message preserved, retry committed after release")
}

func TestNTFSReadOnlyAppend(t *testing.T) {
	s, path := newSessionFixture(t)
	file := filepath.Join(filepath.Dir(path), sessionRelativePath("a"))
	if err := os.Chmod(file, 0o400); err != nil {
		t.Fatal(err)
	}
	req := CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, ClientMessageID: "guard", Content: "pending"}
	_, _, blocked := s.CreateMessageOnce(req)
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if blocked == nil {
		t.Fatal("unexpected write of read-only session")
	}
	checkRestarted(t, path, "first")
	if _, created, err := s.CreateMessageOnce(req); err != nil || !created {
		t.Fatalf("retry: %v, %v", created, err)
	}
	if _, created, err := s.CreateMessageOnce(req); err != nil || created {
		t.Fatalf("duplicate: %v, %v", created, err)
	}
	checkRestarted(t, path, "first", "pending")
}
