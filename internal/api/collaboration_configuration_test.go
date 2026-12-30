package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/team"
)

func TestCollaborationConfigurationOnlySharesDirectory(t *testing.T) {
	root := t.TempDir()
	room := apitypes.Room{Type: apitypes.RoomTypeOnDemand}
	cfg, err := validateCollaborationConfiguration(room, &taskconfig.Config{WorkspaceDir: root})
	if err != nil || cfg.WorkspaceDir != root {
		t.Fatalf("%+v %v", cfg, err)
	}
	for _, invalid := range []taskconfig.Config{{ModelID: "override"}, {ExecutionMode: "danger-full-access"}, {WorkspaceDir: "../outside"}, {WorkspaceDir: root + "/missing"}} {
		if _, err := validateCollaborationConfiguration(room, &invalid); err == nil {
			t.Fatalf("accepted %+v", invalid)
		}
	}
}

func TestUnavailableWorkingDirectoryHasStableAPIErrorCode(t *testing.T) {
	code, status := knownAPIError(taskconfig.ErrWorkingDirectoryUnavailable, http.StatusBadRequest)
	if code != "working_directory_unavailable" || status != http.StatusBadRequest {
		t.Fatalf("knownAPIError() = %q, %d", code, status)
	}
}

func TestCreateRoomRejectsUnavailableWorkingDirectory(t *testing.T) {
	h := &Handler{im: im.NewService()}
	missing := filepath.Join(t.TempDir(), "missing")
	payload, err := json.Marshal(apitypes.CreateRoomRequest{
		Title:           "Bad directory",
		Type:            apitypes.RoomTypeOnDemand,
		ClientRequestID: "bad-directory",
		Configuration:   &taskconfig.Config{WorkspaceDir: missing},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/rooms", strings.NewReader(string(payload))))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("room creation returned %d: %s", w.Code, w.Body.String())
	}
	var response struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode error response: %v (%s)", err, w.Body.String())
	}
	if response.Error.Code != "working_directory_unavailable" {
		t.Fatalf("error code = %q, want working_directory_unavailable", response.Error.Code)
	}
}

func TestRoomTakesTeamGuideSnapshot(t *testing.T) {
	svc := team.NewService()
	meta, err := svc.CreateTeam(team.CreateTeamInput{Title: "Writers", LeadAgentID: "manager", CollaborationGuide: "Review shared files before delivery"})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{teamSvc: svc}
	req := apitypes.CreateRoomRequest{Type: apitypes.RoomTypeOnDemand, SourceTeamID: meta.ID}
	if err := h.applyRoomTeamGuide(&req); err != nil {
		t.Fatal(err)
	}
	cleared := ""
	if _, err := svc.UpdateTeam(team.UpdateTeamInput{TeamID: meta.ID, CollaborationGuide: &cleared}); err != nil {
		t.Fatal(err)
	}
	if req.CollaborationGuide != meta.CollaborationGuide {
		t.Fatal("existing room guide changed")
	}
	next := apitypes.CreateRoomRequest{Type: apitypes.RoomTypeOnDemand, SourceTeamID: meta.ID}
	if err := h.applyRoomTeamGuide(&next); err != nil || next.CollaborationGuide != "" {
		t.Fatal("new room did not use cleared guide")
	}
}

func TestNewScionRoomGuideIncludesRoomOperationsAndTeamSnapshot(t *testing.T) {
	messages := im.NewService()
	teams := team.NewService()
	custom := "Have a second reader verify every source."
	meta, err := teams.CreateTeam(team.CreateTeamInput{
		Title: "Researchers", LeadAgentID: "manager", CollaborationGuide: custom,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages, teamSvc: teams}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) {
		t.Fatal("creating a fixture room should not contact Scion")
		return nil, nil
	}
	create := func(locale, teamID, requestID string) apitypes.Room {
		t.Helper()
		data, err := json.Marshal(apitypes.CreateRoomRequest{
			Title: "Research", Type: apitypes.RoomTypeScion, ScionRepository: "acme/demo",
			Locale: locale, SourceTeamID: teamID, ClientRequestID: requestID,
		})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/rooms", strings.NewReader(string(data))))
		if w.Code != http.StatusCreated {
			t.Fatalf("room creation returned %d: %s", w.Code, w.Body.String())
		}
		var room apitypes.Room
		if err := json.Unmarshal(w.Body.Bytes(), &room); err != nil {
			t.Fatal(err)
		}
		for _, token := range []string{"room_scion_inspect", "room_scion_work", "mention_ids"} {
			if strings.Count(room.CollaborationGuide, token) != 1 {
				t.Fatalf("missing or duplicate %s in %q", token, room.CollaborationGuide)
			}
		}
		return room
	}

	plain := create("zh", "", "plain")
	if !strings.Contains(plain.CollaborationGuide, "前置交付") {
		t.Fatal("Chinese default guide missing")
	}
	first := create("en", meta.ID, "team")
	if !strings.Contains(first.CollaborationGuide, "prerequisite deliveries") ||
		!strings.HasSuffix(first.CollaborationGuide, "\n\n"+custom) {
		t.Fatalf("English default and team guide did not compose: %q", first.CollaborationGuide)
	}
	changed := "Keep findings in the evidence table."
	if _, err := teams.UpdateTeam(team.UpdateTeamInput{TeamID: meta.ID, CollaborationGuide: &changed}); err != nil {
		t.Fatal(err)
	}
	if retry := create("en", meta.ID, "team"); retry.ID != first.ID || retry.CollaborationGuide != first.CollaborationGuide {
		t.Fatal("retry replaced the original room's guide")
	}
	if next := create("en", meta.ID, "another"); !strings.HasSuffix(next.CollaborationGuide, "\n\n"+changed) {
		t.Fatal("the next room did not inherit the updated team guide")
	}
}

func TestTeamChangesDoNotRewriteExistingCollaboration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	messages, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	teams := team.NewService()
	meta, err := teams.CreateTeam(team.CreateTeamInput{Title: "Writers", LeadAgentID: "manager", MemberAgentIDs: []string{"dev"}, CollaborationGuide: "Keep docs in docs/"})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages, teamSvc: teams}
	req := apitypes.CreateRoomRequest{Title: "First", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand, SourceTeamID: meta.ID, ClientRequestID: "first"}
	if err := h.applyRoomTeamGuide(&req); err != nil {
		t.Fatal(err)
	}
	first, err := messages.CreateRoom(req)
	if err != nil {
		t.Fatal(err)
	}
	changed := "Write reports in reports/"
	if _, err := teams.UpdateTeam(team.UpdateTeamInput{TeamID: meta.ID, CollaborationGuide: &changed, MemberAgentIDs: []string{"qa"}, SetMemberAgentIDs: true}); err != nil {
		t.Fatal(err)
	}
	next := req
	next.ClientRequestID = "second"
	next.MemberIDs = []string{"qa"}
	if err := h.applyRoomTeamGuide(&next); err != nil {
		t.Fatal(err)
	}
	second, err := messages.CreateRoom(next)
	if err != nil {
		t.Fatal(err)
	}
	if second.CollaborationGuide != changed || second.Configuration.WorkspaceDir == first.Configuration.WorkspaceDir {
		t.Fatal("new room did not take independent settings")
	}
	if err := teams.DeleteTeam(meta.ID); err != nil {
		t.Fatal(err)
	}
	messages, err = im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	h.im = messages
	// Lost-response retry must work after source Team deletion and server restart.
	req.CollaborationGuide = "not the saved guide"
	if err := h.applyRoomTeamGuide(&req); err != nil {
		t.Fatal(err)
	}
	retry, err := messages.CreateRoom(req)
	if err != nil || retry.ID != first.ID || retry.CollaborationGuide != first.CollaborationGuide || !slices.Equal(retry.Members, first.Members) {
		t.Fatalf("old room changed: %+v, %v", retry, err)
	}
	added, err := messages.AddRoomMembers(im.AddRoomMembersRequest{RoomID: first.ID, InviterID: "admin", UserIDs: []string{"qa"}})
	if err != nil || added.CollaborationGuide != first.CollaborationGuide || added.Configuration.WorkspaceDir != first.Configuration.WorkspaceDir {
		t.Fatalf("room membership edit lost saved settings: %+v %v", added, err)
	}
	other, _ := messages.Room(second.ID)
	if !slices.Equal(other.Members, second.Members) {
		t.Fatal("membership edit affected another room")
	}
}
