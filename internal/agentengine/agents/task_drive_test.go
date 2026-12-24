package agents

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/auth"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/taskconfig"
)

func TestMountedTaskDirectory(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "Project", "docs")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "note.txt")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, want string
		err        error
	}{
		{"", root, nil}, {root, root, nil}, {folder, folder, nil}, {filepath.Dir(root), "", driveworkspace.ErrFilePath},
		{file, "", driveworkspace.ErrFileMissing}, {filepath.Join(root, "missing"), "", driveworkspace.ErrFileMissing},
	} {
		got, err := mountedTaskDirectory(root, tc.path)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%q: got %q, %v", tc.path, got, err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err == nil {
		if _, err := mountedTaskDirectory(root, filepath.Join(root, "outside")); err == nil {
			t.Error("accepted external directory")
		}
	}
}

func TestTaskDriveChecksTheCurrentAccountBeforeMounting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	login := func(site, user string) {
		t.Helper()
		if err := store.Save(auth.Record{Account: auth.Account{BaseURL: site, UserID: user, UserUUID: "uuid-" + user}, Tokens: auth.Tokens{AccessToken: "test-token"}}); err != nil {
			t.Fatal(err)
		}
	}
	login(auth.StageCSGHubBaseURL, "alice")
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	const wantID = "personal-4f7d16cf226f0872050578b5a0d37e9d2e2b8fab7b9c994d85ec310f800f132d"
	if drive.ID != wantID {
		t.Fatalf("drive_id changed: %s", drive.ID)
	}
	folder := filepath.Join(drive.Point, "project")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	paths := []string{folder, " " + folder + " "}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(folder, alias); err == nil {
		paths = append(paths, alias)
	}
	for _, dir := range paths {
		cfg := taskconfig.Config{WorkspaceDir: dir}
		if _, err := ResolveTaskDrive(cfg, false); !errors.Is(err, ErrDriveSelectionDenied) {
			t.Fatalf("permission for %s: %v", dir, err)
		}
		selected, err := ResolveTaskDrive(cfg, true)
		if err != nil || selected.Path != folder || selected.DriveID() != drive.ID {
			t.Fatalf("resolved directory %v, %v", selected, err)
		}
	}
	service := new(WorkspaceService)
	selected, err := ResolveTaskDrive(taskconfig.Config{WorkspaceDir: drive.Point}, true)
	if err != nil {
		t.Fatal(err)
	}
	// A user can have the same ID on two sites, or use another managed Hub
	// for the same public site and mount point.
	for _, account := range []auth.Account{
		{BaseURL: auth.QACSGHubBaseURL, UserID: "alice", UserUUID: "uuid-alice"},
		{LoginMethod: auth.LoginMethodToken, OpenCSGBaseURL: auth.StageOpenCSGBaseURL, BaseURL: "https://hub.internal.example.org", UserID: "alice", UserUUID: "uuid-alice"},
	} {
		if err := store.Save(auth.Record{Account: account, Tokens: auth.Tokens{AccessToken: "test-token"}}); err != nil {
			t.Fatal(err)
		}
		next, err := driveworkspace.PersonalTaskDrive()
		if err != nil || next.ID != drive.ID {
			t.Fatalf("expected same Drive ID across sites: %v", err)
		}
		if got, err := service.OpenTaskDirectory(t.Context(), selected); !errors.Is(err, driveworkspace.ErrAccountChanged) || got != "" {
			t.Fatalf("opened an old connection after switching site: %q, %v", got, err)
		}
	}
	login(auth.StageCSGHubBaseURL, "bob")
	if _, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{DriveID: drive.ID}); !errors.Is(err, driveworkspace.ErrAccountChanged) {
		t.Fatalf("another account used the saved Drive ID: %v", err)
	}
	if _, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{WorkspaceDir: drive.Point}); !errors.Is(err, driveworkspace.ErrFilePath) {
		t.Fatalf("another account used the saved directory: %v", err)
	}
	login("https://custom.example.org", "alice")
	for _, cfg := range []taskconfig.Config{{DriveID: drive.ID}, {WorkspaceDir: drive.Point}} {
		if _, err := service.TaskDriveRoot(t.Context(), cfg); !errors.Is(err, driveworkspace.ErrServiceUnavailable) {
			t.Fatal(err)
		}
	}
	local := t.TempDir()
	if got, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{WorkspaceDir: local}); err != nil || got != local {
		t.Fatal(got, err)
	}
}

func TestTaskDriveAcceptsExistingProductionBindings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	account := auth.Account{BaseURL: auth.DefaultCSGHubBaseURL, UserID: "alice", UserUUID: "uuid-alice"}
	if err := store.Save(auth.Record{Account: account, Tokens: auth.Tokens{AccessToken: "test-token"}}); err != nil {
		t.Fatal(err)
	}
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{
		"personal-9ceb36c0851e24dbd5d709f49a6dc7643be215ff07c0ce03d46e0eb864a3c376",
		"personal-beff069cee9e95b140fceb77656aa7ea288d7cd13e4c80a6d733832463d95364",
	} {
		cfg := taskconfig.Config{WorkspaceDir: filepath.Join(drive.Point, "project"), DriveID: id}
		dir, err := ResolveTaskDrive(cfg, true)
		if err != nil || dir.DriveID() != drive.ID || dir.Path != cfg.WorkspaceDir {
			t.Errorf("resolve saved directory for %s: %q, %v", id, dir.Path, err)
		}
	}
}
