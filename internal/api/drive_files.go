package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"runtime"

	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/utils/filebrowse"
)

type driveFileRequest struct {
	RequireMount bool   `json:"require_mount,omitempty"`
	Resource     string `json:"resource"`
	Path         string `json:"path"`
}

type driveFileOperations interface {
	List(context.Context, string) ([]driveworkspace.FileEntry, error)
	ChildFolderCounts(context.Context, string) (map[string]int, error)
	Mkdir(context.Context, string) error
	Delete(context.Context, string, bool) error
	Upload(context.Context, string, string) error
}

func (h *Handler) openDriveFiles(ctx context.Context, resource string, requireMount bool) (driveFileOperations, error) {
	if h.workspace != nil {
		root, err := h.workspace.DriveFilesRoot(ctx, resource, requireMount)
		if err != nil && (requireMount || !errors.Is(err, driveworkspace.ErrMountUnavailable)) {
			return nil, err
		}
		if root != nil && err == nil {
			return driveworkspace.MountedFiles{Root: root}, nil
		}
	}
	if requireMount {
		return nil, driveworkspace.ErrMountUnavailable
	}
	files, err := driveworkspace.OpenFiles(ctx, resource)
	if err != nil {
		return nil, err
	}
	return files, nil
}

func driveFileError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, driveworkspace.ErrFilePath):
		status = http.StatusBadRequest
	case errors.Is(err, driveworkspace.ErrFileMissing):
		status = http.StatusNotFound
	case errors.Is(err, driveworkspace.ErrFileExists):
		status = http.StatusConflict
	case errors.Is(err, driveworkspace.ErrFileTransfer):
	default:
		writeAgentOperationError(w, err, status)
		return
	}
	writeCodedAPIError(w, status, err.Error(), err.Error())
}

func (h *Handler) driveFileRequest(w http.ResponseWriter, r *http.Request) (driveFileOperations, driveFileRequest) {
	var req driveFileRequest
	if !h.readDriveRequestWithLimit(w, r, &req, 1<<20) {
		return nil, req
	}
	files, err := h.openDriveFiles(r.Context(), req.Resource, req.RequireMount)
	if err != nil {
		driveFileError(w, err)
	}
	return files, req
}

func (h *Handler) handleDriveFileList(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r)
	if files == nil {
		return
	}
	entries, err := files.List(r.Context(), req.Path)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (h *Handler) handleDriveChildFolderCounts(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r)
	if files == nil {
		return
	}
	counts, err := files.ChildFolderCounts(r.Context(), req.Path)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, counts)
}

func (h *Handler) handleDriveFileMkdir(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r)
	if files == nil {
		return
	}
	if err := files.Mkdir(r.Context(), req.Path); err != nil {
		driveFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) handleDriveFileDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Resource  string `json:"resource"`
		Path      string `json:"path"`
		Directory bool   `json:"directory"`
	}
	if !h.readDriveRequest(w, r, &req) {
		return
	}
	if req.Resource == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "Drive resource is required")
		return
	}
	files, err := h.openDriveFiles(r.Context(), req.Resource, false)
	if err == nil {
		err = files.Delete(r.Context(), req.Path, req.Directory)
	}
	if err != nil && !errors.Is(err, driveworkspace.ErrFileMissing) {
		driveFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleDriveFileUpload(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeDrive(w, r) {
		return
	}
	files, err := h.openDriveFiles(r.Context(), r.URL.Query().Get("resource"), false)
	if err != nil {
		driveFileError(w, err)
		return
	}
	tmp, err := os.CreateTemp("", "csgclaw-drive-upload-*")
	if err != nil {
		driveFileError(w, err)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	// Stage the complete request before publishing an object to Drive.
	if _, err = io.Copy(tmp, r.Body); err != nil {
		driveFileError(w, err)
		return
	}
	if err = tmp.Close(); err != nil {
		driveFileError(w, err)
		return
	}
	if err = files.Upload(r.Context(), r.URL.Query().Get("path"), tmp.Name()); err != nil {
		driveFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) canOpenDriveLocally(r *http.Request) bool {
	return (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && h.workspaceOpenRequestAllowed(r)
}

func (h *Handler) handleDriveFileOpen(w http.ResponseWriter, r *http.Request) {
	if !h.canOpenDriveLocally(r) {
		writeCodedAPIError(w, http.StatusForbidden, "workspace_open_denied", "Local file manager is unavailable")
		return
	}
	var req struct {
		Resource string `json:"resource"`
		Path     string `json:"path"`
	}
	if !h.readDriveRequest(w, r, &req) {
		return
	}
	if h.workspace == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "workspace_file_unavailable", "Workspace is unavailable")
		return
	}
	root, err := h.workspace.DriveFilesRoot(r.Context(), req.Resource, false)
	if err != nil {
		driveFileError(w, err)
		return
	}
	if root == nil {
		driveFileError(w, driveworkspace.ErrMountUnavailable)
		return
	}
	entry, err := filebrowse.OpenRelativeRootEntry(root, req.Path)
	if err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "workspace_file_unavailable", "Drive entry is unavailable")
		return
	}
	defer entry.Close()
	info, err := entry.Stat()
	if err != nil {
		driveFileError(w, err)
		return
	}
	h.launchWorkspaceTarget(w, r, workspaceLocation{AbsolutePath: entry.Name(), Directory: info.IsDir()}, "system")
}
