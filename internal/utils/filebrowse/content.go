package filebrowse

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"
)

// SetContentHeaders serves user files as private attachments, including active formats such as HTML.
func SetContentHeaders(header http.Header, name string) {
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	if mediaType := mime.TypeByExtension(filepath.Ext(name)); mediaType != "" {
		header.Set("Content-Type", mediaType)
	}
}

// ServeContent streams an open file, including byte ranges requested by media players.
func ServeContent(w http.ResponseWriter, r *http.Request, file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	SetContentHeaders(w.Header(), info.Name())
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	return nil
}
