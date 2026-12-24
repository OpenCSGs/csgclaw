package api

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"csgclaw/internal/driveworkspace"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) handleDriveDownloadSession(w http.ResponseWriter, r *http.Request) {
	req := driveworkspace.DownloadRequest{ID: chi.URLParam(r, "id"), Action: chi.URLParam(r, "action")}
	driveID := r.URL.Query().Get("drive_id")
	var session *driveworkspace.Session
	if req.Action == "start" {
		var spec struct {
			Path      string `json:"path"`
			Directory *bool  `json:"is_dir"`
			Version   string `json:"version"`
		}
		session = h.readDriveRequest(w, r, &spec)
		if session == nil {
			return
		}
		if spec.Directory == nil || !driveworkspace.ValidFilePath(spec.Path) {
			driveFileError(w, driveworkspace.ErrFilePath)
			return
		}
		req.Path, req.IsDir, req.Version = spec.Path, *spec.Directory, spec.Version
	} else {
		session = h.driveSession(w, r)
		req.Version = strings.Trim(r.Header.Get("If-Match"), "\"")
	}
	if session == nil || !requireDriveID(w, driveID) {
		return
	}
	if r.Method == http.MethodGet {
		req.Action = "part"
		value := r.Header.Get("Range")
		first, last, ok := strings.Cut(strings.TrimPrefix(value, "bytes="), "-")
		var firstErr, lastErr error
		req.Offset, firstErr = strconv.ParseInt(first, 10, 64)
		req.End, lastErr = strconv.ParseInt(last, 10, 64)
		if !ok || !strings.HasPrefix(value, "bytes=") || firstErr != nil || lastErr != nil || req.Offset < 0 || req.End < req.Offset || req.End-req.Offset >= driveworkspace.DownloadPartSize {
			writeCodedAPIError(w, http.StatusRequestedRangeNotSatisfiable, "invalid_range", "Expected one bounded byte range")
			return
		}
	} else if req.Action != "start" && req.Action != "prepare" && req.Action != "cancel" {
		driveFileError(w, driveworkspace.ErrFilePath)
		return
	}
	started := false
	req.WritePart = func(result driveworkspace.DownloadProgress, data []byte) error {
		if !started {
			started = true
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Disposition", "attachment")
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			w.Header().Set("ETag", strconv.Quote(result.Version))
			w.Header().Set("Content-Length", strconv.FormatInt(req.End-req.Offset+1, 10))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", req.Offset, req.End, result.Size))
			w.WriteHeader(http.StatusPartialContent)
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		return nil
	}
	result, err := session.DownloadRange(r.Context(), driveID, req, func() (*os.Root, error) {
		return h.driveFilesRoot(r.Context(), session, driveID, false)
	})
	// After a partial response, the short body signals a retry. Appending
	// an error document would corrupt the bytes of the download.
	if started {
		return
	}
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
