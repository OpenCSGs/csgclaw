package im

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
)

func TestProjectionFiltersBeforePaginationAndOwnsReplyData(t *testing.T) {
	state := projectionFixture(1, 2)
	r := &state.Rooms[0]
	r.Type = apitypes.RoomTypeAutonomous
	// The newer topic contains only private activity from the current user.
	r.Messages[5].SenderID = "user-helper"
	for i, kind := range []string{"activity", "autonomous_task_update"} {
		m := &r.Messages[8+i]
		m.SenderID = AdminUserID
		m.Metadata = map[string]any{"csgclaw": map[string]any{"delivery_kind": kind}}
	}
	r.Messages[6], r.Messages[7] = r.Messages[7], r.Messages[6]
	s := NewServiceFromBootstrap(state)
	result, err := s.ListThreads(r.ID, ThreadListOptions{Limit: 1})
	if err != nil || len(result.Threads) != 1 || result.NextFrom != "1" {
		t.Fatalf("page: %+v, %v", result, err)
	}
	summary := result.Threads[0].Summary
	if summary.RootID != "m-5" || summary.ReplyCount != 2 || summary.LatestReply == nil || summary.LatestReply.ID != "m-7" || summary.CurrentUserParticipated || len(summary.Participants) != 1 {
		t.Fatalf("summary: %+v", summary)
	}
	summary.LatestReply.RelatesTo.EventID = "changed"
	result.Threads[0].Replies[0].Content = "changed"
	page, err := s.ListMessagePage(r.ID, MessagePageOptions{Limit: 1, RefreshIDs: []string{"m-0"}})
	if err != nil || len(page.Refreshed) != 1 || page.Refreshed[0].Thread == nil || len(page.Messages) != 1 || page.Messages[0].Thread == nil || page.Messages[0].Thread.LatestReply.RelatesTo.EventID != "m-5" {
		t.Fatalf("page after mutation: %+v, %v", page, err)
	}
	view, err := s.GetThread(r.ID, "m-5")
	if err != nil || len(view.Replies) != 4 || view.Replies[0].Content == "changed" {
		t.Fatalf("replies: %+v, %v", view.Replies, err)
	}
	mine, err := s.ListThreads(r.ID, ThreadListOptions{Include: ThreadListIncludeParticipated, Limit: 1})
	if err != nil || len(mine.Threads) != 1 || mine.Threads[0].Root.ID != "m-0" || mine.NextFrom != "" {
		t.Fatalf("participated: %+v, %v", mine, err)
	}
}

func TestRoomHeaderMatchesRoomWithoutTranscript(t *testing.T) {
	s := NewServiceFromBootstrap(projectionFixture(1, 2))
	full, _ := s.Room("room-0")
	full.Messages, full.Threads = nil, nil
	header, ok := s.RoomHeader("room-0")
	if !ok || !reflect.DeepEqual(header, full) {
		t.Fatal("header differs from presented metadata")
	}
	header.Members[0] = "changed"
	if again, _ := s.RoomHeader("room-0"); again.Members[0] == "changed" {
		t.Fatal("member mutation escaped the read")
	}
}

func TestSendPreservesOtherSessionEditsAndTransientProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, projectionFixture(3, 1)); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.DeliverMessage(DeliverMessageRequest{RoomID: "room-1", SenderID: AdminUserID, MessageID: "temp", Content: "partial", Transient: true, Metadata: map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity"}}})
	if err != nil {
		t.Fatal(err)
	}
	external, _ := s.Room("room-2")
	external.Messages[0].Content = "updated externally"
	if err := saveRoomMessagesForState(path, external); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMessage(CreateMessageRequest{RoomID: "room-0", SenderID: AdminUserID, Content: "sent"}); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := restarted.Room("room-1"); len(r.Messages) != 1 {
		t.Fatal("unrelated transient progress was checkpointed")
	}
	if r, _ := restarted.Room("room-0"); len(r.Messages) != 2 || r.Messages[1].Content != "sent" {
		t.Fatal("new message not persisted")
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Room("room-2"); r.Messages[0].Content != "updated externally" {
		t.Fatal("external edit masked by another session's save")
	}
}

func TestWorkspaceThreadPreviewFiltersBeforeSortingTiedTimestamps(t *testing.T) {
	state := projectionFixture(1, 5)
	room := &state.Rooms[0]
	room.Type = apitypes.RoomTypeAutonomous
	room.Threads = room.Threads[:1]
	var public []Message
	for i := 1; i < len(room.Messages); i++ {
		m := &room.Messages[i]
		m.CreatedAt = time.Unix(int64(i*37%7)+100, 0).UTC()
		m.RelatesTo = &MessageRelation{RelType: RelationTypeThread, EventID: "m-0"}
		if i%4 == 0 {
			m.Metadata = map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity"}}
		} else {
			public = append(public, *m)
		}
	}
	slices.SortFunc(public, func(a, b Message) int { return a.CreatedAt.Compare(b.CreatedAt) })
	s := NewServiceFromBootstrap(state)
	summary := s.WorkspaceBootstrap().Rooms[0].SidebarMessages[0].Thread
	if summary.ReplyCount != len(public) || summary.LatestReply.ID != public[len(public)-1].ID {
		t.Fatalf("workspace preview order changed: %+v", summary)
	}
}
