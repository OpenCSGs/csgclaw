package api

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"csgclaw/internal/driveworkspace"
)

func (h *Handler) handleDriveFileDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		drivePathRequest
		Entries []struct {
			Name  string `json:"name"`
			IsDir *bool  `json:"is_dir"`
		} `json:"entries"`
	}
	session := h.readDriveRequestWithLimit(w, r, &req, 1<<20)
	if session == nil || !req.valid(w, true) {
		return
	}
	selected := make([]driveworkspace.DownloadEntry, 0, len(req.Entries))
	for _, entry := range req.Entries {
		if entry.IsDir == nil {
			writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "is_dir is required for each download entry")
			return
		}
		selected = append(selected, driveworkspace.DownloadEntry{Name: entry.Name, IsDir: *entry.IsDir})
	}
	files, err := h.openDriveFiles(r.Context(), session, req.DriveID, false)
	if err != nil {
		driveFileError(w, err)
		return
	}
	// Finish reading the selection before publishing an attachment. A failed
	// transfer can then return a coded error instead of a partial download.
	tmp, err := os.CreateTemp("", "csgclaw-drive-download-*")
	if err != nil {
		driveFileError(w, driveworkspace.ErrFileTransfer)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	name, kind, err := driveworkspace.WriteDownload(r.Context(), files, req.Path, selected, tmp)
	if err != nil {
		driveFileError(w, err)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+strings.ReplaceAll(url.QueryEscape(name), "+", "%20"))
	http.ServeContent(w, r, name, time.Time{}, tmp)
}
