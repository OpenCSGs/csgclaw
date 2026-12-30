package driveworkspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func testMountPoint(t *testing.T) string {
	t.Helper()
	login(t, "alice")
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	drive, err := session.PersonalDrive()
	if err != nil {
		t.Fatal(err)
	}
	var manager Manager
	point, err := manager.prepareMountParent(drive.Point)
	if err != nil {
		t.Fatal(err)
	}
	return point
}

func createTestJunction(t *testing.T, point, target string) {
	t.Helper()
	if err := os.Mkdir(point, 0700); err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(point)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	data := junctionData(target, target)
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &n, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPreparePointRecoversStaleWinFspJunction(t *testing.T) {
	point := testMountPoint(t)
	createTestJunction(t, point, testWinFspTarget)
	for range 2 {
		if err := preparePoint(point); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(point); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("WinFsp needs an absent mount point, got %v", err)
		}
	}
}

func TestPreparePointPreservesExistingWindowsPaths(t *testing.T) {
	for _, name := range []string{"directory", "file", "live junction", "broken junction", "other account", "busy mount", "redirected parent"} {
		t.Run(name, func(t *testing.T) {
			point := testMountPoint(t)
			switch name {
			case "directory":
				if err := os.Mkdir(point, 0700); err != nil {
					t.Fatal(err)
				}
			case "file":
				if err := os.WriteFile(point, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			case "live junction", "broken junction":
				target := t.TempDir()
				if name == "broken junction" {
					target = filepath.Join(target, "missing")
				}
				createTestJunction(t, point, `\??\`+target)
			case "other account":
				point = filepath.Join(filepath.Dir(point), "bob")
				createTestJunction(t, point, testWinFspTarget)
			case "busy mount":
				createTestJunction(t, point, testWinFspTarget)
				path, err := windows.UTF16PtrFromString(point)
				if err != nil {
					t.Fatal(err)
				}
				h, err := windows.CreateFile(path, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
					nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer windows.CloseHandle(h)
			case "redirected parent":
				if err := os.Remove(filepath.Dir(point)); err != nil {
					t.Fatal(err)
				}
				createTestJunction(t, filepath.Dir(point), `\??\`+t.TempDir())
				createTestJunction(t, point, testWinFspTarget)
			}
			before, err := os.Lstat(point)
			if err != nil {
				t.Fatal(err)
			}
			if err := preparePoint(point); err == nil {
				t.Fatal("accepted existing path")
			}
			after, err := os.Lstat(point)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("changed existing path: %v", err)
			}
		})
	}
}
