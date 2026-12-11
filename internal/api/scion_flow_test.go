package api

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

func TestScionFlowEnforcesOrderOwnerAndHumanReview(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	svc, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	flow := &apitypes.CollaborationFlow{Kind: apitypes.FlowKindLinear, Stages: []apitypes.FlowStage{
		{ID: "draft", Title: "Draft", Owner: "dev", HumanReview: true},
		{ID: "check", Title: "Check", Owner: "qa", DependsOn: []string{"draft"}},
	}}
	req := apitypes.CreateRoomRequest{Title: "flow", Type: apitypes.RoomTypeScion, CreatorID: "admin", MemberIDs: []string{"dev", "qa"}, ScionRepository: "acme/demo", Flow: flow}
	if err := validateScionRoom(&req); err != nil {
		t.Fatal(err)
	}
	room, err := svc.CreateRoom(req)
	if err != nil || room.Flow == nil || room.Flow.Stages[1].Status != apitypes.FlowStatusWaiting {
		t.Fatalf("flow room was not created: %+v %v", room.Flow, err)
	}
	done := make(chan struct{})
	defer close(done)
	h := &Handler{im: svc, eventStreamShutdown: done, participantBridge: im.NewParticipantBridge("")}
	base := strings.Repeat("a", 66)
	remote := &testScion{branches: map[string]string{"trunk": base}, issues: map[int]scionIssue{}, deps: map[int][]int{}, files: map[string]string{}}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	ctx := context.Background()
	create := func(actor, stage, path string) error {
		_, err := h.scionConversation(ctx, room.ID, actor, scionWorkInput{Operation: "create", Title: "Revise draft", Path: path, FlowStage: stage}, false)
		return err
	}
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "create", Title: "Loose", Path: "x.md"}, false); err == nil {
		t.Fatal("work outside the flow was accepted")
	}
	if create("qa", "draft", "draft.md") == nil || create("dev", "check", "draft.md") == nil {
		t.Fatal("a member started another member's stage")
	}
	if create("qa", "check", "draft.md") == nil {
		t.Fatal("a downstream stage started before its input")
	}
	if err := create("dev", "draft", "draft.md"); err != nil {
		t.Fatal(err)
	}
	if err := create("dev", "draft", "draft.md"); err != nil || len(remote.issues) != 1 {
		t.Fatalf("a retry must reuse the stage issue: %v", err)
	}
	if create("dev", "draft", "other.md") == nil {
		t.Fatal("a stage accepted a second issue")
	}
	if _, err := h.scionConversation(ctx, room.ID, "qa", scionWorkInput{Operation: "claim", Number: 1}, false); err == nil {
		t.Fatal("a non-owner claimed the stage issue")
	}
	for _, op := range []string{"claim", "deliver"} {
		if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: op, Number: 1, Content: "Draft"}, false); err != nil {
			t.Fatalf("%s: %v", op, err)
		}
	}
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "close", Number: 1}, false); err == nil {
		t.Fatal("an agent closed a stage on its own")
	}
	if create("qa", "check", "draft.md") == nil {
		t.Fatal("a stage waiting for human review released its successor")
	}
	current, _ := svc.Room(room.ID)
	if got := apitypes.FlowView(current).Stages[0].Status; got != apitypes.FlowStatusReview {
		t.Fatalf("delivery should wait for review, got %s", got)
	}

	remote.failClose = true
	failed := httptest.NewRecorder()
	h.Routes().ServeHTTP(failed, httptest.NewRequest("POST", "/api/v1/rooms/"+room.ID+"/flow/stages/draft/approve", nil))
	current, _ = svc.Room(room.ID)
	if failed.Code == 200 || current.Flow.Stages[0].Approved || current.Flow.Stages[1].Status != apitypes.FlowStatusWaiting {
		t.Fatalf("failed remote closure released the stage: HTTP %d, %+v", failed.Code, current.Flow)
	}
	remote.failClose = false
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/rooms/"+room.ID+"/flow/stages/draft/approve", nil))
		if w.Code != 200 {
			t.Fatalf("approve %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/rooms/"+room.ID+"/flow/stages/check/approve", nil))
	if w.Code != 409 {
		t.Fatalf("a stage without a review gate was approved: %d", w.Code)
	}
	notices := 0
	current, _ = svc.Room(room.ID)
	for _, m := range current.Messages {
		if strings.Contains(m.Content, "Approved stage") {
			notices++
			if !strings.Contains(m.Content, `<at user_id="`) {
				t.Fatalf("approval notice should mention ready downstream owner with tag: %s", m.Content)
			}
		}
	}
	if notices != 1 {
		t.Fatalf("expected one approval message, got %d", notices)
	}
	if remote.closed != 1 {
		t.Fatalf("approved stage issue should close immediately, closed=%d", remote.closed)
	}
	if err := create("qa", "check", "draft.md"); err != nil {
		t.Fatal(err)
	}
	if remote.closed != 1 || len(remote.deps[2]) != 1 || remote.deps[2][0] != 1 {
		t.Fatalf("accepted input was not closed and linked: closed=%d deps=%v", remote.closed, remote.deps)
	}
	if _, err := h.scionConversation(ctx, room.ID, "qa", scionWorkInput{Operation: "claim", Number: 2}, false); err != nil {
		t.Fatal(err)
	}
	deliver := scionWorkInput{Operation: "deliver", Number: 2, Content: "Verified"}
	remote.failClose = true
	if _, err := h.scionConversation(ctx, room.ID, "qa", deliver, false); err == nil {
		t.Fatal("automatic stage reported success despite failed remote closure")
	}
	// Reload the persisted checkpoint as a new handler without the old lease.
	restored, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Handler{im: restored, participantBridge: im.NewParticipantBridge("")}
	restarted.scionRooms.connect = h.scionRooms.connect
	current, _ = restored.Room(room.ID)
	if current.Flow.Stages[1].Status != apitypes.FlowStatusActive || apitypes.FlowAccepted(current.Flow.Stages[1], current.ScionWork) {
		t.Fatal("unclosed automatic delivery was marked done after restart")
	}
	remote.failClose = false
	for range 2 {
		if _, err := restarted.scionConversation(ctx, room.ID, "qa", deliver, false); err != nil {
			t.Fatal(err)
		}
	}
	if remote.closed != 2 || remote.commits != 2 {
		t.Fatalf("retry duplicated publication or closure: %d commits, %d closures", remote.commits, remote.closed)
	}
	r := httptest.NewRecorder()
	restarted.Routes().ServeHTTP(r, httptest.NewRequest("GET", "/api/v1/rooms/"+room.ID+"/flow", nil))
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"status":"done"`) {
		t.Fatalf("flow view: %d %s", r.Code, r.Body.String())
	}
	notice, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", MentionID: "qa", Content: "Status?"})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "qa", SourceID: notice.ID})
	if err != nil || !turn.ScionFlow || !strings.Contains(turn.SnapshotJSON, `"flow"`) {
		t.Fatalf("flow missing from the turn context: %+v %v", turn, err)
	}
}
