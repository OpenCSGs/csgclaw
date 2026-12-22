package workspace

import (
	"fmt"
	"mime"
	"path/filepath"
	"strings"

	"csgclaw/internal/utils/filebrowse"
)

// LocalOutput validates against the same root used by the file menu. It retains
// no file handle or copy. An empty path requests normal snapshot delivery.
func LocalOutput(root, name string) (string, error) {
	relative := filepath.ToSlash(filepath.Clean(name))
	if strings.HasPrefix(mime.TypeByExtension(filepath.Ext(relative)), "image/") {
		return "", nil
	}
	if !filepath.IsLocal(name) || strings.ContainsAny(relative, "\r\n\\") || strings.HasPrefix(relative, ".csgclaw/engine-inputs/") || strings.HasPrefix(relative, ".csgclaw/attachments/") {
		return "", fmt.Errorf("expected a persistent workspace file")
	}
	file, err := filebrowse.OpenFile(root, relative)
	if err != nil {
		return "", err
	}
	// linkedWorkspacePath rejects colons even when URL-encoded. IsLocal
	// already rejects them on Windows, but they are valid in Unix names.
	if strings.Contains(relative, ":") {
		return "", file.Close()
	}
	return relative, file.Close()
}
