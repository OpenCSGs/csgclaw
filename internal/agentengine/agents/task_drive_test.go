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
	const wantID = "personal-8afa62682a6d11eb310825fe406453222bfcf83ab6b031c7db7e75c91569e329"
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
	for _, account := range []struct{ site, user string }{
		{auth.StageCSGHubBaseURL, "bob"},
		{auth.DefaultCSGHubBaseURL, "alice"},
	} {
		login(account.site, account.user)
		if _, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{DriveID: drive.ID}); !errors.Is(err, driveworkspace.ErrAccountChanged) {
			t.Fatalf("%s on %s: %v", account.user, account.site, err)
		}
		if _, err := service.TaskDriveRoot(t.Context(), taskconfig.Config{WorkspaceDir: drive.Point}); !errors.Is(err, driveworkspace.ErrFilePath) {
			t.Fatalf("%s on %s: %v", account.user, account.site, err)
		}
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
