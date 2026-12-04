package api

import (
	"csgclaw/internal/driveworkspace"
	"encoding/json"
	"net/http"
)

func (h *Handler) handleDriveDirectories(w http.ResponseWriter, r *http.Request) {
	if !h.localManagementRequestAllowed(r) {
		writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Drive requires local or management access")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var d driveworkspace.BrowseRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid Drive directory")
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
