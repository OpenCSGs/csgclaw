package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"csgclaw/internal/driveworkspace"
)

func (h *Handler) authorizeDrive(w http.ResponseWriter, r *http.Request) bool {
	if !h.localManagementRequestAllowed(r) {
		writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Drive requires local or management access")
		return false
	}
	if err := driveworkspace.CheckAvailability(); err != nil {
		writeAgentOperationError(w, err, http.StatusUnauthorized)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}

func (h *Handler) readDriveRequest(w http.ResponseWriter, r *http.Request, dest any) bool {
	return h.readDriveRequestWithLimit(w, r, dest, 8192)
}

func (h *Handler) readDriveRequestWithLimit(w http.ResponseWriter, r *http.Request, dest any, limit int64) bool {
	if !h.authorizeDrive(w, r) {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid Drive request")
		return false
	}
	return true
}

func (h *Handler) handleDriveMissingDirectories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Resource string   `json:"resource"`
		Paths    []string `json:"paths"`
	}
	if !h.readDriveRequestWithLimit(w, r, &req, 1<<20) {
		return
	}
	if req.Resource == "" || len(req.Paths) > 20 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Expected a Drive and up to 20 recent directories")
		return
	}
	if h.workspace == nil {
		driveFileError(w, driveworkspace.ErrMountUnavailable)
		return
	}
	root, err := h.workspace.DriveFilesRoot(r.Context(), req.Resource, true)
	if err != nil {
		driveFileError(w, err)
		return
	}
	if root == nil {
		driveFileError(w, driveworkspace.ErrMountUnavailable)
		return
	}
	missing, err := (driveworkspace.MountedFiles{Root: root}).MissingDirectories(r.Context(), req.Paths)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, missing)
}

func (h *Handler) CloseDriveUsage() { h.driveUsage.Close() }

func (h *Handler) handleDriveSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Resource string `json:"resource"`
		Query    string `json:"query"`
		Cursor   int    `json:"cursor"`
	}
	if !h.readDriveRequest(w, r, &req) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Resource == "" || req.Query == "" || req.Cursor < 0 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Expected a Drive resource, search term and nonnegative cursor")
		return
	}
	files, err := driveworkspace.OpenFiles(r.Context(), req.Resource)
	if err != nil {
		driveFileError(w, err)
		return
	}
	result, err := h.driveUsage.Search(r.Context(), files, req.Query, req.Cursor)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleDriveUsage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Resource string `json:"resource"`
		Path     string `json:"path"`
		Refresh  bool   `json:"refresh,omitempty"`
	}
	if !h.readDriveRequest(w, r, &req) {
		return
	}
	if req.Resource == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Drive resource is required")
		return
	}
	files, err := driveworkspace.OpenFiles(r.Context(), req.Resource)
	if err != nil {
		driveFileError(w, err)
		return
	}
	usage, err := h.driveUsage.Read(files, req.Path, req.Refresh)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (h *Handler) handlePersonalDrive(w http.ResponseWriter, r *http.Request) {
	if !h.readDriveRequest(w, r, &struct{}{}) {
		return
	}
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	canOpen := h.canOpenDriveLocally(r) && h.workspace != nil
	if canOpen {
		root, err := h.workspace.DriveFilesRoot(r.Context(), drive.ID, false)
		canOpen = err == nil && root != nil
	}
	writeJSON(w, http.StatusOK, struct {
		driveworkspace.PersonalDrive
		CanOpenLocally bool `json:"can_open_locally"`
	}{drive, canOpen})
}
