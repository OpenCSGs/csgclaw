//go:build !windows

package discovery

import (
	"os"
	"path/filepath"
)

func isRootEntryLink(_ string, entry os.DirEntry) bool {
	return entry.Type()&os.ModeSymlink != 0
}

// CanonicalPath resolves symlinks to the canonical path.
func CanonicalPath(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}
