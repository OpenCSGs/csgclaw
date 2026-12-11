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
	// Recorded by the previous mount layout for this account and Hub.
	const oldID = "personal-8afa62682a6d11eb310825fe406453222bfcf83ab6b031c7db7e75c91569e329"
	if drive.ID != oldID {
		t.Fatalf("drive_id changed: %s", drive.ID)
	}
	oldRoot := filepath.Join(home, "CSGDrive", "8afa62682a6d11eb310825fe")
	for _, savedID := range []string{oldID, ""} {
		for _, subdir := range []string{"", filepath.Join("project", "reports")} {
			cfg := taskconfig.Config{DriveID: savedID, WorkspaceDir: filepath.Join(oldRoot, subdir)}
			got, err := ResolveTaskDrive(cfg, true)
			want := filepath.Join(home, "CSGDrive", "opencsg-stg", "alice", subdir)
			if err != nil || got.Path != want || got.DriveID() != oldID {
				t.Fatalf("legacy folder %q resolved to %v, %v", cfg.WorkspaceDir, got, err)
			}
		}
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
	login(auth.StageCSGHubBaseURL, "bob")
	for _, tc := range []struct {
		id   string
		want error
	}{{oldID, driveworkspace.ErrAccountChanged}, {"", driveworkspace.ErrFilePath}} {
		_, err := ResolveTaskDrive(taskconfig.Config{DriveID: tc.id, WorkspaceDir: oldRoot}, true)
		if !errors.Is(err, tc.want) {
			t.Fatalf("another account's legacy directory: %v", err)
		}
	}
	if _, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{DriveID: drive.ID}); !errors.Is(err, driveworkspace.ErrAccountChanged) {
		t.Fatal(err)
	}
	if _, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{WorkspaceDir: drive.Point}); !errors.Is(err, driveworkspace.ErrFilePath) {
		t.Fatal(err)
	}
	login(auth.DefaultCSGHubBaseURL, "alice")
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
