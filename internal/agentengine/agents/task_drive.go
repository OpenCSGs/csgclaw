package agents

import (
	"context"
	"os"
	"path/filepath"

	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/taskconfig"
)

func (s *WorkspaceService) TaskDriveRoot(ctx context.Context, cfg taskconfig.Config) (string, error) {
	if cfg.DriveID == "" {
		if cfg.WorkspaceDir == "" {
			return "", nil
		}
		parent, err := driveworkspace.PersonalMountParent()
		if err != nil {
			return "", err
		}
		if !insideDrive(parent, cfg.WorkspaceDir) {
			return cfg.WorkspaceDir, nil
		}
	}
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		return "", err
	}
	if cfg.DriveID != "" && drive.ID != cfg.DriveID {
		return "", driveworkspace.ErrAccountChanged
	}
	if cfg.WorkspaceDir != "" && !insideDrive(drive.Point, cfg.WorkspaceDir) {
		return "", driveworkspace.ErrFilePath
	}
	if err := s.driveMounts.Ensure(ctx, drive.ID); err != nil {
		return "", err
	}
	return mountedTaskDirectory(drive.Point, cfg.WorkspaceDir)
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
