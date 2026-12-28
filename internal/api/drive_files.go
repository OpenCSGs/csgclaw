package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"runtime"
	"time"

	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/utils/filebrowse"
)

type driveFileRequest struct {
	ExistOK bool `json:"exist_ok,omitempty"`
	drivePathRequest
	RequireMount bool `json:"require_mount,omitempty"`
	HideHidden   bool `json:"hide_hidden,omitempty"`
}

type driveFileOperations interface {
	driveworkspace.DownloadSource
	Search(context.Context, *driveworkspace.UsageCache, string, int) (driveworkspace.SearchResults, error)
	List(context.Context, string) ([]driveworkspace.FileEntry, error)
	ChildFolderCounts(context.Context, string, bool) (map[string]int, error)
	Mkdir(context.Context, string) error
	EnsureDirectory(context.Context, string) error
	Delete(context.Context, string, bool) error
	driveworkspace.UploadTarget
}

func (h *Handler) driveFilesRoot(ctx context.Context, session *driveworkspace.Session, resource string, requireMount bool) (*os.Root, error) {
	if h.workspace == nil {
		return nil, nil
	}
	root, err := h.workspace.DriveFilesRoot(ctx, *session, resource, requireMount)
	if !requireMount && errors.Is(err, driveworkspace.ErrMountUnavailable) {
		return nil, nil
	}
	return root, err
}

func (h *Handler) openDriveFiles(ctx context.Context, session *driveworkspace.Session, resource string, requireMount bool) (driveFileOperations, error) {
	root, err := h.driveFilesRoot(ctx, session, resource, requireMount)
	if err != nil {
		return nil, err
	}
	if root != nil {
		return driveworkspace.MountedFiles{Root: root, DirectoryTimes: h.driveUsage.DirectoryTimes(*session)}, nil
	}
	if requireMount {
		return nil, driveworkspace.ErrMountUnavailable
	}
	files, err := session.OpenFiles(ctx, resource)
	if err != nil {
		return nil, err
	}
	files.DirectoryTimes = h.driveUsage.DirectoryTimes(*session)
	return files, nil
}

func driveFileError(w http.ResponseWriter, err error) {
	var entry *driveworkspace.EntryError
	if errors.As(err, &entry) {
		err = entry.Err
	}
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, driveworkspace.ErrFilePath), errors.Is(err, driveworkspace.ErrDownloadUnsupported):
		status = http.StatusBadRequest
	case errors.Is(err, driveworkspace.ErrFileMissing):
		status = http.StatusNotFound
	case errors.Is(err, driveworkspace.ErrDownloadCache):
		status = http.StatusInsufficientStorage
	case errors.Is(err, driveworkspace.ErrDownloadExpired):
		status = http.StatusGone
	case errors.Is(err, driveworkspace.ErrDownloadChanged), errors.Is(err, driveworkspace.ErrDownloadTypeChanged),
		errors.Is(err, driveworkspace.ErrUploadChanged), errors.Is(err, driveworkspace.ErrUploadExpired),
		errors.Is(err, driveworkspace.ErrFileExists), errors.Is(err, driveworkspace.ErrUploadFolderExists),
		errors.Is(err, driveworkspace.ErrUploadParentFile):
		status = http.StatusConflict
	case errors.Is(err, driveworkspace.ErrFileTransfer):
	default:
		writeAgentOperationError(w, err, status)
		return
	}
	if entry != nil {
		writeJSON(w, status, map[string]any{"error": map[string]string{"code": err.Error(), "message": entry.Error(), "file_path": entry.Path}})
		return
	}
	writeCodedAPIError(w, status, err.Error(), err.Error())
}

func (h *Handler) driveFileRequest(w http.ResponseWriter, r *http.Request, allowRoot bool) (driveFileOperations, driveFileRequest) {
	var req driveFileRequest
	session := h.readDriveRequestWithLimit(w, r, &req, 1<<20)
	if session == nil || !req.valid(w, allowRoot) {
		return nil, req
	}
	files, err := h.openDriveFiles(r.Context(), session, req.DriveID, req.RequireMount)
	if err != nil {
		driveFileError(w, err)
	}
	return files, req
}

type driveListEntry struct {
	driveworkspace.EntryRef
	Name       string    `json:"name"`
	SizeBytes  *int64    `json:"size_bytes,omitempty"`
	ModifiedAt time.Time `json:"modified_at,omitzero"`
	MimeType   string    `json:"mime_type"`
}

func (h *Handler) handleDriveFileContent(w http.ResponseWriter, r *http.Request) {
	session := h.driveSession(w, r)
	query := r.URL.Query()
	req := drivePathRequest{DriveID: query.Get("drive_id"), Path: query.Get("path")}
	if session == nil || !req.valid(w, false) {
		return
	}
	files, err := h.openDriveFiles(r.Context(), session, req.DriveID, false)
	if err != nil {
		driveFileError(w, err)
		return
	}
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if err := driveworkspace.ServeFileContent(w, r, files, req.Path); err != nil {
		driveFileError(w, err)
	}
}

func (h *Handler) handleDriveFileList(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r, true)
	if files == nil {
		return
	}
	entries, err := listDriveDirectory(r.Context(), files, req.Path)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Entries []driveListEntry `json:"entries"`
	}{entries})
}

func listDriveDirectory(ctx context.Context, files driveFileOperations, directory string) ([]driveListEntry, error) {
	entries, err := files.List(ctx, directory)
	if err != nil {
		return nil, err
	}
	listed := make([]driveListEntry, 0, len(entries))
	for i := range entries {
		entry := &entries[i]
		item := driveListEntry{
			EntryRef:   driveworkspace.EntryRef{Path: path.Join(directory, entry.Name), IsDir: entry.IsDir},
			Name:       entry.Name,
			ModifiedAt: entry.ModTime,
			MimeType:   entry.MimeType,
		}
		if !entry.IsDir && entry.Size >= 0 {
			item.SizeBytes = &entry.Size
		}
		listed = append(listed, item)
	}
	return listed, nil
}

func (h *Handler) handleDriveChildFolderCounts(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r, true)
	if files == nil {
		return
	}
	counts, err := files.ChildFolderCounts(r.Context(), req.Path, req.HideHidden)
	if err != nil {
		driveFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		FolderCounts map[string]int `json:"folder_counts"`
	}{counts})
}

func (h *Handler) handleDriveFileMkdir(w http.ResponseWriter, r *http.Request) {
	files, req := h.driveFileRequest(w, r, false)
	if files == nil {
		return
	}
	mkdir := files.Mkdir
	if req.ExistOK {
		mkdir = files.EnsureDirectory
	}
	if err := mkdir(r.Context(), req.Path); err != nil {
		driveFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) handleDriveFileDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		drivePathRequest
		IsDir *bool `json:"is_dir"`
	}
	session := h.readDriveRequest(w, r, &req)
	if session == nil || !req.valid(w, false) {
		return
	}
	if req.IsDir == nil {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_request", "is_dir is required")
		return
	}
	files, err := h.openDriveFiles(r.Context(), session, req.DriveID, false)
	if err == nil {
		err = deleteDriveEntry(r.Context(), files, driveworkspace.EntryRef{Path: req.Path, IsDir: *req.IsDir})
	}
	if err != nil {
		driveFileError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func deleteDriveEntry(ctx context.Context, files driveFileOperations, entry driveworkspace.EntryRef) error {
	err := files.Delete(ctx, entry.Path, entry.IsDir)
	if errors.Is(err, driveworkspace.ErrFileMissing) {
		return nil
	}
	return err
}

func (h *Handler) handleDriveFileUpload(w http.ResponseWriter, r *http.Request) {
	session := h.driveSession(w, r)
	if session == nil {
		return
	}
	query := r.URL.Query()
	req := drivePathRequest{DriveID: query.Get("drive_id"), Path: query.Get("path")}
	if !req.valid(w, false) {
		return
	}
	files, err := h.openDriveFiles(r.Context(), session, req.DriveID, false)
	if err != nil {
		driveFileError(w, err)
		return
	}
	saved, err := driveworkspace.UploadWithConflict(r.Context(), files, req.Path, r.Body, r.ContentLength, query.Get("conflict"))
	if err != nil {
		driveFileError(w, err)
		return
	}
	if saved != req.Path {
		writeJSON(w, http.StatusCreated, map[string]string{"name": path.Base(saved)})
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
	var req drivePathRequest
	session := h.readDriveRequest(w, r, &req)
	if session == nil || !req.valid(w, false) {
		return
	}
	if h.workspace == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "workspace_file_unavailable", "Workspace is unavailable")
		return
	}
	root, err := h.workspace.DriveFilesRoot(r.Context(), *session, req.DriveID, false)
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
