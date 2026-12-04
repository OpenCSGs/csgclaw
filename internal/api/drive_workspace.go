package api

import (
	"csgclaw/internal/driveworkspace"
	"encoding/json"
	"net/http"
)

func (h *Handler) readDriveRequest(w http.ResponseWriter, r *http.Request, dest any) bool {
	if !h.localManagementRequestAllowed(r) {
		writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Drive requires local or management access")
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid Drive request")
		return false
	}
	return true
}

func (h *Handler) handleDriveConnect(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Address   string `json:"address"`
		AccessKey string `json:"access_key"`
	}
	if !h.readDriveRequest(w, r, &input) {
		return
	}
	result, err := driveworkspace.Connect(r.Context(), input.Address, input.AccessKey)
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleDriveDirectories(w http.ResponseWriter, r *http.Request) {
	var d driveworkspace.BrowseRequest
	if !h.readDriveRequest(w, r, &d) {
		return
	}
	result, err := driveworkspace.Browse(r.Context(), d)
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleDriveDefaults(w http.ResponseWriter, r *http.Request) {
	if !h.localManagementRequestAllowed(r) {
		writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Drive requires local or management access")
		return
	}
	address, err := driveworkspace.DefaultAddress()
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"address": address})
}
