package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"csgclaw/internal/driveworkspace"
)

type drivePathRequest struct {
	DriveID string `json:"drive_id"`
	Path    string `json:"path"`
}

func requireDriveID(w http.ResponseWriter, id string) bool {
	if id == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "drive_id is required")
		return false
	}
	return true
}

func (req drivePathRequest) valid(w http.ResponseWriter, allowRoot bool) bool {
	if !requireDriveID(w, req.DriveID) {
		return false
	}
	if req.Path == "" && allowRoot {
		return true
	}
	if !driveworkspace.ValidFilePath(req.Path) {
		driveFileError(w, driveworkspace.ErrFilePath)
		return false
	}
	return true
}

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
	if err := dec.Decode(&dest); err != nil || dest == nil || dec.Decode(new(any)) != io.EOF {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid Drive request")
		return false
	}
	return true
}

func (h *Handler) handleDriveMissingDirectories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DriveID string   `json:"drive_id"`
		Paths   []string `json:"paths"`
	}
	if !h.readDriveRequestWithLimit(w, r, &req, 1<<20) || !requireDriveID(w, req.DriveID) {
		return
	}
	if req.Paths == nil || len(req.Paths) > 20 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "paths must be an array of up to 20 directories")
		return
	}
	if h.workspace == nil {
		driveFileError(w, driveworkspace.ErrMountUnavailable)
		return
	}
	root, err := h.workspace.DriveFilesRoot(r.Context(), req.DriveID, true)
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
	writeJSON(w, http.StatusOK, struct {
		MissingPaths []string `json:"missing_paths"`
	}{missing})
}

func (h *Handler) CloseDriveUsage() { h.driveUsage.Close() }

func (h *Handler) handleDriveSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DriveID string `json:"drive_id"`
		Query   string `json:"query"`
		Cursor  int    `json:"cursor"`
	}
	if !h.readDriveRequest(w, r, &req) || !requireDriveID(w, req.DriveID) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" || req.Cursor < 0 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "query must contain a search term and cursor must be nonnegative")
		return
	}
	files, err := driveworkspace.OpenFiles(r.Context(), req.DriveID)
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
		drivePathRequest
		Refresh bool `json:"refresh,omitempty"`
	}
	if !h.readDriveRequest(w, r, &req) || !req.valid(w, true) {
		return
	}
	files, err := driveworkspace.OpenFiles(r.Context(), req.DriveID)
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
