package api

import (
	"encoding/json"
	"net/http"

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
