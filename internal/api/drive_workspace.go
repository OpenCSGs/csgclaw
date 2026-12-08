package api

import (
	"csgclaw/internal/config"
	"csgclaw/internal/driveworkspace"

	"encoding/json"
	"net/http"
)

func (h *Handler) authorizeDrive(w http.ResponseWriter, r *http.Request) bool {
	if !h.localManagementRequestAllowed(r) {
		writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Drive requires local or management access")
		return false
	}
	if err := driveworkspace.RequireLogin(); err != nil {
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

func (h *Handler) handleDriveConnect(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Address string `json:"address"`
	}
	if !h.readDriveRequest(w, r, &input) {
		return
	}
	result, err := driveworkspace.Connect(r.Context(), input.Address, "")
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleDriveDirectories(w http.ResponseWriter, r *http.Request) {
	var d struct {
		Address string `json:"address"`
		driveworkspace.Directory
	}
	if !h.readDriveRequest(w, r, &d) {
		return
	}
	result, err := driveworkspace.Browse(r.Context(), driveworkspace.BrowseRequest{Address: d.Address, Directory: d.Directory})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) handleDriveDefaults(w http.ResponseWriter, r *http.Request) {
	if !h.readDriveRequest(w, r, &struct{}{}) {
		return
	}
	address, err := driveworkspace.DefaultAddress()
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"address": address, "can_open_locally": h.canOpenDriveLocally(r)})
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
	writeJSON(w, http.StatusOK, map[string]string{"id": drive.ID, "user_id": drive.User, "mount_point": drive.Point})
}

func (h *Handler) handleDriveResources(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IncludePersonal bool `json:"include_personal"`
	}
	if !h.readDriveRequest(w, r, &input) {
		return
	}
	if input.IncludePersonal {
		personal, err := driveworkspace.PersonalTaskDrive()
		if err != nil {
			writeAgentOperationError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, []driveworkspace.SavedResource{personal})
		return
	}
	path, err := config.DefaultStatePath()
	if err != nil {
		writeAgentOperationError(w, err, http.StatusInternalServerError)
		return
	}
	items, err := driveworkspace.ListResources(path)
	if err != nil {
		writeAgentOperationError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) handleDriveResourceSave(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID       string                  `json:"id"`
		Resource driveworkspace.Resource `json:"resource"`
	}
	if !h.readDriveRequest(w, r, &input) {
		return
	}
	path, err := config.DefaultStatePath()
	if err != nil {
		writeAgentOperationError(w, err, http.StatusInternalServerError)
		return
	}
	if err := input.Resource.BindAccount(); err != nil {
		writeAgentOperationError(w, err, http.StatusUnauthorized)
		return
	}
	if input.Resource.Point != "" {
		manager := driveworkspace.Manager{}
		if err := manager.PrepareParent(r.Context(), input.Resource.Options()); err != nil {
			writeAgentOperationError(w, err, http.StatusBadRequest)
			return
		}
	}
	saved, err := driveworkspace.SaveResource(path, input.ID, input.Resource, false)
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (h *Handler) handleDriveResourceRemove(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string `json:"id"`
	}
	if !h.readDriveRequest(w, r, &input) {
		return
	}
	path, err := config.DefaultStatePath()
	if err == nil {
		err = driveworkspace.RemoveResource(path, input.ID)
	}
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
}
