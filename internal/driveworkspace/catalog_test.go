package driveworkspace

import (
	"errors"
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
