package driveworkspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCloudDriveCatalogUsesSignedInAccountAndPreservesRoomSelections(t *testing.T) {
	login(t, "alice")
	path := filepath.Join(t.TempDir(), "state.json")
	r := Resource{Directory: Directory{Bucket: "shared", Prefix: "project"}, Point: filepath.Join(t.TempDir(), "mount"), Connection: Connection{Address: defaultIAM, User: "unrelated", Workspace: "unrelated"}}
	if err := r.BindAccount(); err != nil || r.User != "alice" || r.Workspace != "alice" {
		t.Fatalf("bound account: %q/%q, %v", r.User, r.Workspace, err)
	}
	first, err := SaveResource(path, "", r, false)
	if err != nil {
		t.Fatal(err)
	}
	r.Prefix = "another"
	second, err := SaveResource(path, first.ID, r, false)
	if err != nil {
		t.Fatal(err)
	}
	items, err := ListResources(path)
	if err != nil || len(items) != 1 || items[0].ID != second.ID {
		t.Fatalf("active resources: %v, %v", items, err)
	}
	all, err := ReadResources(path)
	if err != nil || !all[first.ID].Archived || all[first.ID].Prefix != "project" {
		t.Fatal("lost saved conversation selection", err)
	}
	login(t, "bob")
	items, err = ListResources(path)
	if err != nil || len(items) != 0 {
		t.Fatal("another account could list saved resources", err)
	}
	if err := RemoveResource(path, second.ID); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("unexpected remove result", err)
	}
	if err := second.CheckAccount(); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("unexpected mount authorization", err)
	}
}

func TestDefaultMountPointSkipsExistingAndSavedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	state := filepath.Join(home, "state.json")
	resource := Resource{Directory: Directory{Bucket: "shared"}, Connection: Connection{Address: defaultIAM, User: "alice", Workspace: "alice"}}
	first, err := SaveResource(state, "", resource, false)
	if err != nil || first.Point != filepath.Join(home, "CSGDrive") {
		t.Fatalf("first mount: %v, %v", first, err)
	}
	if err := os.Mkdir(filepath.Join(home, "CSGDrive-2"), 0700); err != nil {
		t.Fatal(err)
	}
	again, err := SaveResource(state, "", resource, false)
	if err != nil || again.ID != first.ID {
		t.Fatalf("repeat save: %v, %v", again, err)
	}
	resource.Prefix = "project"
	next, err := SaveResource(state, "", resource, false)
	if err != nil || next.Point != filepath.Join(home, "CSGDrive-3") {
		t.Fatalf("second mount: %v, %v", next, err)
	}
	resource.Prefix = "renamed"
	edited, err := SaveResource(state, next.ID, resource, false)
	if err != nil || edited.Point != next.Point {
		t.Fatalf("edited mount: %v, %v", edited, err)
	}
	if _, err := os.Lstat(next.Point); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("save created mount directory: %v", err)
	}
}
