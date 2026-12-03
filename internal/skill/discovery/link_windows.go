//go:build windows

package discovery

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func isRootEntryLink(dir string, entry os.DirEntry) bool {
	if entry.Type()&os.ModeSymlink != 0 {
		return true
	}
	if entry.Type()&os.ModeIrregular == 0 {
		return false
	}
	// Go 1.23+ marks Windows directory junctions as ModeIrregular rather than
	// ModeSymlink; os.Readlink succeeds only for reparse links (symlinks and junctions).
	_, err := os.Readlink(filepath.Join(dir, entry.Name()))
	return err == nil
}

// CanonicalPath resolves symlinks and Windows directory junctions (mount points)
// so skill discovery and catalog validation agree on the real target path.
func CanonicalPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		if _, linkErr := os.Readlink(resolved); linkErr != nil {
			return resolved, nil
		}
	}
	return finalPathByHandle(path)
}

func finalPathByHandle(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		p,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 260)
	for {
		// 0 == FILE_NAME_NORMALIZED | VOLUME_NAME_DOS.
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return stripWin32ExtendedPrefix(windows.UTF16ToString(buf[:n])), nil
		}
		buf = make([]uint16, n+1)
	}
}

func stripWin32ExtendedPrefix(path string) string {
	if strings.HasPrefix(path, `\\?\UNC\`) {
		return `\\` + strings.TrimPrefix(path, `\\?\UNC\`)
	}
	return strings.TrimPrefix(path, `\\?\`)
}
