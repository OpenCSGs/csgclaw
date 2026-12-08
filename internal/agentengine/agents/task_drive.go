package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/localstore"
	"csgclaw/internal/taskconfig"
)

func (s *Controller) migrateProfileDrives() error {
	if !localstore.IsRootStatePath(s.state) {
		return nil
	}
	changed := false
	for id, a := range s.agents {
		if a.RuntimeOptions[driveworkspace.Option] == nil {
			continue
		}
		r, err := driveworkspace.ResourceFromOptions(a.RuntimeOptions)
		if err != nil {
			return err
		}
		if _, err = driveworkspace.SaveResource(s.state, "", r, true); err != nil {
			return err
		}
		delete(a.RuntimeOptions, driveworkspace.Option)
		delete(a.RuntimeOptions, "local_workspace_dir")
		s.agents[id] = a
		rt := s.runtimeRecords[a.RuntimeID]
		rt.Options = a.RuntimeOptions
		s.runtimeRecords[a.RuntimeID] = rt
		changed = true
	}
	if changed {
		return s.saveLocked()
	}
	return nil
}

func (s *WorkspaceService) TaskDriveRoot(ctx context.Context, cfg taskconfig.Config, newSelection bool) (string, error) {
	if cfg.DriveID == "" && cfg.WorkspaceDir == "" {
		return "", nil
	}
	items, err := driveworkspace.ReadResources(s.state)
	if err != nil {
		return "", err
	}
	var item driveworkspace.SavedResource
	if cfg.DriveID == "" && newSelection {
		// Draft workspace requests identify their directory by its absolute path.
		if parent, err := driveworkspace.PersonalMountParent(); err == nil && insideDrive(parent, cfg.WorkspaceDir) {
			personal, err := driveworkspace.PersonalTaskDrive()
			if err != nil {
				return "", err
			}
			if insideDrive(personal.Point, cfg.WorkspaceDir) {
				cfg.DriveID = personal.ID
			}
		}
	}
	if driveworkspace.IsPersonalDrive(cfg.DriveID) {
		item, err = driveworkspace.ResolvePersonalTaskDrive(ctx, cfg.DriveID)
		if err != nil {
			return "", err
		}
	} else if cfg.DriveID != "" {
		var found bool
		item, found = items[cfg.DriveID]
		if !found || newSelection && item.Archived {
			return "", errors.New("cloud drive not found")
		}
	} else {
		// A draft file browser sends its local path before a room exists. Use the
		// nearest configured mount. Legacy rooms store only the mount point.
		for _, saved := range items {
			if newSelection {
				if saved.Archived || !insideDrive(saved.Point, cfg.WorkspaceDir) {
					continue
				}
			} else if !saved.Legacy || saved.Point != cfg.WorkspaceDir {
				continue
			}
			if item.ID != "" && saved.Point == item.Point {
				return "", errors.New("multiple cloud drives use this directory")
			}
			if item.ID == "" || insideDrive(item.Point, saved.Point) {
				item = saved
			}
		}
		if item.ID == "" {
			return cfg.WorkspaceDir, nil
		}
	}
	if cfg.WorkspaceDir != "" && !insideDrive(item.Point, cfg.WorkspaceDir) {
		return "", driveworkspace.ErrFilePath
	}
	if err := item.CheckAccount(); err != nil {
		return "", err
	}
	if cfg.DriveID != "" || newSelection {
		item.Workspace = item.User
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = s.driveMounts.Ensure(ctx, "drive:"+item.ID, item.Options()); err != nil {
		return "", err
	}
	return mountedTaskDirectory(item.Point, cfg.WorkspaceDir)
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
