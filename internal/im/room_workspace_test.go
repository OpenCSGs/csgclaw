package im

import (
	"bytes"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/auth"
	"csgclaw/internal/taskconfig"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLegacyDriveRoomKeepsItsFolderAfterSignIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const id = "personal-8afa62682a6d11eb310825fe406453222bfcf83ab6b031c7db7e75c91569e329"
	old := filepath.Join(home, "CSGDrive", "8afa62682a6d11eb310825fe", "Reports", "June")
	want := filepath.Join(home, "CSGDrive", "opencsg-stg", "alice", "Reports", "June")
	path := filepath.Join(home, "im", "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	req := CreateRoomRequest{CreatorID: "admin", Title: "Reports", Type: apitypes.RoomTypeOnDemand, ClientRequestID: "saved-request", Configuration: &taskconfig.Config{DriveID: id, WorkspaceDir: old}}
	saved, err := svc.CreateRoom(req)
	if err != nil {
		t.Fatal(err)
	}
	svc, err = NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(auth.Record{Account: auth.Account{BaseURL: auth.StageCSGHubBaseURL, UserID: "alice", UserUUID: "uuid-alice"}, Tokens: auth.Tokens{AccessToken: "test-session"}}); err != nil {
		t.Fatal(err)
	}
	room, ok := svc.Room(saved.ID)
	if !ok || room.Configuration.WorkspaceDir != want || room.Configuration.DriveID != id {
		t.Fatalf("displayed room configuration: %+v", room.Configuration)
	}
	for _, cfg := range []*taskconfig.Config{req.Configuration, room.Configuration} {
		retry := req
		retry.Configuration = cfg
		got, err := svc.CreateRoom(retry)
		if err != nil || got.ID != saved.ID {
			t.Fatalf("creation retry: %s, %v", got.ID, err)
		}
	}
	if _, err := svc.UpdateRoom(saved.ID, UpdateRoomRequest{Configuration: room.Configuration}); err != nil {
		t.Fatal(err)
	}
	svc, err = NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, ok := svc.Room(saved.ID)
	if !ok || *reloaded.CreationWorkspaceDir != want || *reloaded.Configuration != *room.Configuration {
		t.Fatalf("reloaded room configuration: %+v", reloaded.Configuration)
	}
}

func TestLegacyCollaborationKeepsConfigurationAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		name          string
		configuration *taskconfig.Config
	}{
		{name: "without configuration"},
		{name: "empty configuration", configuration: &taskconfig.Config{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// In-memory creation models a room saved before shared directories existed.
			legacy := NewService()
			room, err := legacy.CreateRoom(CreateRoomRequest{Title: "Existing work", CreatorID: "user-admin", Type: apitypes.RoomTypeOnDemand, Configuration: tc.configuration})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "state.json")
			if err := SaveBootstrap(path, legacy.Bootstrap()); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				restored, err := NewServiceFromPath(path)
				if err != nil {
					t.Fatal(err)
				}
				got, ok := restored.Room(room.ID)
				if !ok || !reflect.DeepEqual(got.Configuration, tc.configuration) {
					t.Fatalf("legacy room configuration changed: %+v", got.Configuration)
				}
				if !got.IsOnDemand() || got.ManagerID != room.ManagerID || !reflect.DeepEqual(got.Members, room.Members) {
					t.Fatal("legacy collaboration routing changed")
				}
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), "workspaces")); !os.IsNotExist(err) {
				t.Fatalf("loading legacy rooms created a shared workspace: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("loading legacy rooms rewrote saved state")
			}
		})
	}
}

func TestCollaborationOwnsWorkspaceAndGuideAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	create := func() Room {
		room, err := svc.CreateRoom(CreateRoomRequest{Title: "Build", CreatorID: "user-admin", Type: apitypes.RoomTypeOnDemand, SourceTeamID: "team-1", CollaborationGuide: "Write docs in docs/; review before delivery"})
		if err != nil {
			t.Fatal(err)
		}
		return room
	}
	first, second := create(), create()
	if first.Configuration == nil || second.Configuration == nil || first.Configuration.WorkspaceDir == second.Configuration.WorkspaceDir {
		t.Fatal("rooms must have independent directories")
	}
	file := filepath.Join(first.Configuration.WorkspaceDir, "shared.txt")
	if err := os.WriteFile(file, []byte("collaboration output"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateRoom(first.ID, UpdateRoomRequest{Configuration: &taskconfig.Config{WorkspaceDir: second.Configuration.WorkspaceDir}}); err == nil {
		t.Fatal("changed active room root")
	}
	restored, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := restored.Room(first.ID)
	if got.Configuration.WorkspaceDir != first.Configuration.WorkspaceDir || got.CollaborationGuide != first.CollaborationGuide || got.SourceTeamID != "team-1" {
		t.Fatalf("lost room settings: %+v", got)
	}
	if err := restored.DeleteRoom(first.ID); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "collaboration output" {
		t.Fatal("deleting chat must preserve shared outputs", err)
	}
}

func TestCollaborationCreationRetryKeepsOriginalTeamAndDirectory(t *testing.T) {
	for _, automatic := range []bool{true, false} {
		t.Run(fmt.Sprint("automatic=", automatic), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			svc, err := NewServiceFromPath(path)
			if err != nil {
				t.Fatal(err)
			}
			req := CreateRoomRequest{Title: "Build", CreatorID: "admin", Type: apitypes.RoomTypeOnDemand, SourceTeamID: "team-a", ClientRequestID: "retry", CollaborationGuide: "Original guide"}
			if !automatic {
				req.Configuration = &taskconfig.Config{WorkspaceDir: t.TempDir()}
			}
			first, err := svc.CreateRoom(req)
			if err != nil {
				t.Fatal(err)
			}
			// Mutating a returned value must not alter the persisted creation intent.
			*first.CreationWorkspaceDir = "corrupted"
			svc, err = NewServiceFromPath(path)
			if err != nil {
				t.Fatal(err)
			}
			req.CollaborationGuide = "Later Team guide"
			got, err := svc.CreateRoom(req)
			if err != nil || got.ID != first.ID || got.CollaborationGuide != first.CollaborationGuide {
				t.Fatalf("retry changed snapshot: %+v %v", got, err)
			}
			for _, change := range []func(*CreateRoomRequest){
				func(r *CreateRoomRequest) { r.SourceTeamID = "team-b" },
				func(r *CreateRoomRequest) { r.Configuration = &taskconfig.Config{WorkspaceDir: t.TempDir()} },
				func(r *CreateRoomRequest) {
					if automatic {
						r.Configuration = &taskconfig.Config{WorkspaceDir: first.Configuration.WorkspaceDir}
					} else {
						r.Configuration = nil
					}
				},
			} {
				other := req
				change(&other)
				if _, err := svc.CreateRoom(other); err == nil {
					t.Fatal("accepted different creation intent with the same request ID")
				}
			}
			data, err := json.Marshal(got)
			if err != nil || bytes.Contains(data, []byte("creation_workspace_dir")) || bytes.Contains(data, []byte("CreationWorkspaceDir")) {
				t.Fatalf("private metadata leaked: %s %v", data, err)
			}
		})
	}
}

func TestScionRoomBindingSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	req := CreateRoomRequest{Title: "Scion", CreatorID: "user-admin", Type: apitypes.RoomTypeScion, ScionRepository: "acme/demo", ClientRequestID: "new-scion-room"}
	r, err := svc.CreateRoom(req)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := restored.Room(r.ID)
	wantDir := filepath.Join(filepath.Dir(path), "workspaces", r.ID)
	if !ok || got.Type != apitypes.RoomTypeScion || got.IsAutonomous() || got.ScionRepository != "acme/demo" || got.ScionBranch != "" || requestedWorkspaceDir(got.Configuration) != wantDir {
		t.Fatalf("Scion binding lost after restart: %+v", got)
	}
	files, err := os.ReadDir(wantDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("expected an empty shared workspace without a checkout: %v, %v", files, err)
	}
	retry, err := restored.CreateRoom(req)
	if err != nil || retry.ID != r.ID || requestedWorkspaceDir(retry.Configuration) != wantDir {
		t.Fatalf("room retry lost shared workspace: %+v %v", retry.Configuration, err)
	}
	if _, err := restored.UpdateRoom(r.ID, UpdateRoomRequest{Configuration: &taskconfig.Config{WorkspaceDir: t.TempDir()}}); err == nil {
		t.Fatal("Scion cannot be rebound to a local path")
	}
}

func TestExistingScionDirectGetsRoomDirectoryAndKeepsModel(t *testing.T) {
	legacy := NewService()
	req := CreateRoomRequest{Title: "Direct", CreatorID: "admin", IsDirect: true, MemberIDs: []string{ManagerUserID}, ScionRepository: "acme/demo", Configuration: &taskconfig.Config{ModelID: "existing"}}
	r, err := legacy.CreateRoom(req)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, legacy.Bootstrap()); err != nil {
		t.Fatal(err)
	}
	want := taskconfig.Config{ModelID: "existing", WorkspaceDir: filepath.Join(filepath.Dir(path), "workspaces", r.ID)}
	for range 2 {
		svc, err := NewServiceFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := svc.Room(r.ID)
		if !ok || !got.IsDirect || got.Configuration == nil || *got.Configuration != want {
			t.Fatalf("lost direct room configuration: %+v", got.Configuration)
		}
	}
}

func TestScionRoundtableWorkPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	room, err := s.CreateRoom(CreateRoomRequest{Title: "Remote", CreatorID: "user-admin", Type: apitypes.RoomTypeScion, ScionRepository: "org/demo"})
	if err != nil {
		t.Fatal(err)
	}
	item := apitypes.ScionWorkItem{Number: 10, Path: "report.md", Base: "initial", Branch: "task/work"}
	if err = s.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
		t.Fatal(err)
	}
	item.Commit = "verified"
	if err = s.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
		t.Fatal(err)
	}
	restored, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := restored.Room(room.ID)
	if !ok || len(got.ScionWork) != 1 || got.ScionWork[0] != item || requestedWorkspaceDir(got.Configuration) == "" {
		t.Fatalf("lost remote work: %+v", got.ScionWork)
	}
	if err = restored.RecordScionWork(room.ID, "org/other", item); err == nil {
		t.Fatal("wrong repo accepted")
	}
}
