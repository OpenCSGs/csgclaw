package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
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

func (h *Handler) driveRequestAllowed(r *http.Request) bool {
	if workspaceAgentRequest(r) || workspaceOriginProtection.Check(r) != nil {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	// The gateway controls access to the personal workspace. SessionForRequest
	// checks its owner against the signed-in OpenCSG account.
	if strings.TrimSpace(os.Getenv("CSGCLAW_NAME")) != "" && strings.TrimSpace(os.Getenv("CSGHUB_USER_UUID")) != "" {
		return !localWorkspaceClient(r)
	}
	if !localWorkspaceClient(r) {
		token := strings.TrimSpace(h.serverAccessToken)
		return token != "" && r.Header.Get("Authorization") == "Bearer "+token
	}
	return h.localManagementRequestAllowed(r)
}

func (h *Handler) driveSession(w http.ResponseWriter, r *http.Request) *driveworkspace.Session {
	w.Header().Set("Cache-Control", "no-store")
	if !h.driveRequestAllowed(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="csgclaw"`)
		writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Workspace access requires authentication")
		return nil
	}
	session, err := driveworkspace.SessionForRequest(r.Context())
	if err != nil {
		driveFileError(w, err)
		return nil
	}
	return &session
}

func (h *Handler) readDriveRequest(w http.ResponseWriter, r *http.Request, dest any) *driveworkspace.Session {
	return h.readDriveRequestWithLimit(w, r, dest, 8192)
}

func (h *Handler) readDriveRequestWithLimit(w http.ResponseWriter, r *http.Request, dest any, limit int64) *driveworkspace.Session {
	session := h.driveSession(w, r)
	if session == nil {
		return nil
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dest); err != nil || dest == nil || dec.Decode(new(any)) != io.EOF {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid Drive request")
		return nil
	}
	return session
}

func (h *Handler) handleDriveMissingDirectories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DriveID string   `json:"drive_id"`
		Paths   []string `json:"paths"`
	}
	session := h.readDriveRequestWithLimit(w, r, &req, 1<<20)
	if session == nil || !requireDriveID(w, req.DriveID) {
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
	root, err := h.workspace.DriveFilesRoot(r.Context(), *session, req.DriveID, true)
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
		DriveID    string `json:"drive_id"`
		Query      string `json:"query"`
		Cursor     int    `json:"cursor"`
		HideHidden bool   `json:"hide_hidden,omitempty"`
	}
	session := h.readDriveRequest(w, r, &req)
	if session == nil || !requireDriveID(w, req.DriveID) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" || req.Cursor < 0 {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "query must contain a search term and cursor must be nonnegative")
		return
	}
	files, err := session.OpenFiles(r.Context(), req.DriveID)
	if err != nil {
		driveFileError(w, err)
		return
	}
	result, err := h.driveUsage.Search(r.Context(), files, req.Query, req.Cursor, req.HideHidden)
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
	session := h.readDriveRequest(w, r, &req)
	if session == nil || !req.valid(w, true) {
		return
	}
	files, err := session.OpenFiles(r.Context(), req.DriveID)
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
	session := h.readDriveRequest(w, r, &struct{}{})
	if session == nil {
		return
	}
	drive, err := session.PersonalDrive()
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	mountStatus := "unknown"
	canOpen := false
	if h.workspace != nil {
		root, err := h.workspace.DriveFilesRoot(r.Context(), *session, drive.ID, false)
		if err == nil {
			mountStatus = "not_mounted"
			if root != nil {
				mountStatus = "mounted"
				canOpen = h.canOpenDriveLocally(r)
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		driveworkspace.PersonalDrive
		CanOpenLocally bool   `json:"can_open_locally"`
		MountStatus    string `json:"mount_status"`
	}{drive, canOpen, mountStatus})
}
