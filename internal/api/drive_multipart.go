package api

import (
	"context"
	"net/http"
	"strconv"

	"csgclaw/internal/driveworkspace"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) handleDriveMultipart(w http.ResponseWriter, r *http.Request) {
	req := driveworkspace.MultipartRequest{ID: chi.URLParam(r, "id"), Action: chi.URLParam(r, "action")}
	var session *driveworkspace.Session
	if req.Action == "start" {
		session = h.readDriveRequest(w, r, &req.Spec)
	} else {
		session = h.driveSession(w, r)
	}
	query := r.URL.Query()
	driveID := query.Get("drive_id")
	if session == nil || !requireDriveID(w, driveID) {
		return
	}
	var files driveFileOperations
	switch req.Action {
	case "start", "complete":
		var err error
		files, err = h.openDriveFiles(r.Context(), session, driveID, false)
		if err != nil {
			driveFileError(w, err)
			return
		}
	case "part":
		req.Number, _ = strconv.Atoi(query.Get("number"))
		req.Body = http.MaxBytesReader(w, r.Body, driveworkspace.UploadPartSize+1)
	case "cancel":
	default:
		driveFileError(w, driveworkspace.ErrFilePath)
		return
	}
	result, err := session.UploadMultipart(r.Context(), driveID, files, req)
	if err != nil {
		driveFileError(w, err)
		return
	}
	if result.Done && req.Action == "complete" {
		if workspace, ok := h.workspace.(interface {
			RefreshDriveUpload(context.Context, driveworkspace.Session, string)
		}); ok {
			workspace.RefreshDriveUpload(r.Context(), *session, result.Path)
		}
	}
	writeJSON(w, http.StatusOK, result)
}
