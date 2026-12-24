package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/taskconfig"
)

type TaskDirectory struct {
	Path  string
	drive driveworkspace.PersonalDrive
}

func (dir TaskDirectory) DriveID() string { return dir.drive.ID }

func (dir TaskDirectory) DriveRoot() string { return dir.drive.Point }

func (dir TaskDirectory) MatchesDriveID(id string) bool { return dir.drive.MatchesID(id) }

// ResolveTaskDrive binds a selected directory to its owner without mounting it.
// A saved directory from before DriveID was recorded follows the same checks.
func ResolveTaskDrive(cfg taskconfig.Config, allowDrive bool) (TaskDirectory, error) {
	return ResolveTaskDriveContext(context.Background(), cfg, allowDrive)
}

func ResolveTaskDriveContext(ctx context.Context, cfg taskconfig.Config, allowDrive bool) (TaskDirectory, error) {
	cfg.WorkspaceDir = taskconfig.NormalizeWorkspaceDir(cfg.WorkspaceDir)
	if cfg.WorkspaceDir == "" && cfg.DriveID == "" {
		return TaskDirectory{}, nil
	}
	parent, err := driveworkspace.PersonalMountParent()
	if err != nil {
		return TaskDirectory{}, err
	}
	if cfg.WorkspaceDir != "" && !insideDrive(parent, cfg.WorkspaceDir) {
		// A local picker may return a symlink to an already mounted directory.
		canonical, pathErr := filepath.EvalSymlinks(cfg.WorkspaceDir)
		canonicalParent, parentErr := filepath.EvalSymlinks(parent)
		if pathErr == nil && parentErr == nil && insideDrive(canonicalParent, canonical) {
			rel, err := filepath.Rel(canonicalParent, canonical)
			if err != nil {
				return TaskDirectory{}, err
			}
			cfg.WorkspaceDir = filepath.Join(parent, rel)
		} else if cfg.DriveID == "" {
			return TaskDirectory{Path: cfg.WorkspaceDir}, nil
		}
	}
	if !allowDrive {
		return TaskDirectory{}, ErrDriveSelectionDenied
	}
	drive, err := driveworkspace.TaskDriveForRequest(ctx)
	if err != nil {
		return TaskDirectory{}, err
	}
	if cfg.DriveID != "" && !drive.MatchesID(cfg.DriveID) {
		return TaskDirectory{}, driveworkspace.ErrAccountChanged
	}
	if cfg.WorkspaceDir == "" {
		cfg.WorkspaceDir = drive.Point
	}
	if !insideDrive(drive.Point, cfg.WorkspaceDir) {
		return TaskDirectory{}, driveworkspace.ErrFilePath
	}
	return TaskDirectory{Path: cfg.WorkspaceDir, drive: drive}, nil
}

var ErrDriveSelectionDenied = errors.New("cloud drive selection requires Drive access")

func (s *WorkspaceService) TaskDriveRoot(ctx context.Context, cfg taskconfig.Config) (string, error) {
	dir, err := ResolveTaskDriveContext(ctx, cfg, true)
	if err != nil {
		return "", err
	}
	return s.OpenTaskDirectory(ctx, dir)
}

func (s *WorkspaceService) OpenTaskDirectory(ctx context.Context, dir TaskDirectory) (string, error) {
	if dir.drive.ID == "" {
		return dir.Path, nil
	}
	if err := s.driveMounts.EnsureDrive(ctx, dir.drive); err != nil {
		return "", errors.Join(driveworkspace.ErrMountUnavailable, err)
	}
	return mountedTaskDirectory(dir.drive.Point, dir.Path)
}

func insideDrive(point, dir string) bool {
	rel, err := filepath.Rel(point, dir)
	return err == nil && filepath.IsAbs(dir) && filepath.IsLocal(rel)
}

func mountedTaskDirectory(point, selected string) (string, error) {
	if selected == "" || selected == point {
		return point, nil
	}
	rel, err := filepath.Rel(point, selected)
	if err != nil || !filepath.IsAbs(selected) || !filepath.IsLocal(rel) {
		return "", driveworkspace.ErrFilePath
	}
	root, err := os.OpenRoot(point)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil || !info.IsDir() {
		return "", driveworkspace.ErrFileMissing
	}
	return filepath.Join(point, rel), nil
}
