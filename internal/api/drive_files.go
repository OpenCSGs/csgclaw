package api

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"runtime"

	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/utils/filebrowse"
)

type driveFileRequest struct {
	Resource string   `json:"resource"`
	Path     string   `json:"path"`
	Names    []string `json:"names,omitempty"`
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

func (h *Handler) driveFileRequest(w http.ResponseWriter, r *http.Request) (*driveworkspace.Files, driveFileRequest) {
	var req driveFileRequest
	if !h.readDriveRequestWithLimit(w, r, &req, 1<<20) {
		return nil, req
	}
	files, err := driveworkspace.OpenFiles(r.Context(), req.Resource)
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

func (h *Handler) handleDriveFileUpload(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeDrive(w, r) {
		return
	}
	files, err := driveworkspace.OpenFiles(r.Context(), r.URL.Query().Get("resource"))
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

func (h *Handler) handleDriveFileContent(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r)
	if files == nil {
		return
	}
	// A failed remote read must not return a successful but truncated download.
	tmp, err := os.CreateTemp("", "csgclaw-drive-download-*")
	if err != nil {
		driveFileError(w, err)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	name := path.Base(req.Path)
	if req.Names != nil {
		name = "drive.zip"
		err = files.Archive(r.Context(), req.Path, req.Names, tmp)
	} else {
		err = files.Content(r.Context(), req.Path, tmp)
	}
	if err != nil {
		driveFileError(w, err)
		return
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		driveFileError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	io.Copy(w, tmp)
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
	if req.Resource == "" {
		personal, err := driveworkspace.PersonalTaskDrive()
		if err != nil {
			driveFileError(w, err)
			return
		}
		req.Resource = personal.ID
	}
	root, err := h.workspace.TaskDriveRoot(r.Context(), taskconfig.Config{DriveID: req.Resource}, true)
	if err != nil {
		driveFileError(w, err)
		return
	}
	entry, err := filebrowse.OpenRelativeEntry(root, req.Path)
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
