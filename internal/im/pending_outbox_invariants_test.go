package im

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
)

// pendingOutboxFixture builds one thread with a delivered root, a pending reply
// to it, and a pending top-level message: every shape a transcript reader could
// be tempted to leak before the turn starts.
func pendingOutboxFixture(t *testing.T, svc *Service) (root, pendingReply, pendingTopLevel Message) {
	t.Helper()
	root, err := svc.CreateMessage(CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "thread root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartThread(StartThreadRequest{RoomID: "room-1", RootMessageID: root.ID}); err != nil {
		t.Fatal(err)
	}
	pendingReply, err = svc.CreateMessage(CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "deferred reply", DeferDelivery: true,
		RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: root.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	pendingTopLevel, err = svc.CreateMessage(CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "not sent yet", DeferDelivery: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return root, pendingReply, pendingTopLevel
}

// Every public reader must agree that an outbox row does not exist yet. The
// flag is enforced by convention at each call site, so this table is what turns
// a new reader that forgets the filter into a red test.
func TestPendingRowsAreInvisibleToEveryReader(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []Room{{ID: "room-1", Title: "Ops", Members: []string{"user-admin"}}},
	})
	root, pendingReply, pendingTopLevel := pendingOutboxFixture(t, svc)
	hidden := map[string]struct{}{pendingReply.ID: {}, pendingTopLevel.ID: {}}
	assertClean := func(name string, messages []Message) {
		t.Helper()
		for _, message := range messages {
			if message.Pending {
				t.Fatalf("%s exposes a pending row: %+v", name, message)
			}
			if _, ok := hidden[message.ID]; ok {
				t.Fatalf("%s exposes the outbox row %s", name, message.ID)
			}
		}
	}

	listed, err := svc.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	assertClean("ListMessages", listed)

	for name, opts := range map[string]MessagePageOptions{
		"default":                {Limit: 20},
		"with thread replies":    {Limit: 20, IncludeThreadReplies: true},
		"thread scope":           {Limit: 20, ThreadRootID: root.ID},
		"with sources":           {Limit: 20, IncludeSources: true},
		"public autonomous only": {Limit: 20, PublicAutonomousOnly: true},
	} {
		page, err := svc.ListMessagePage("room-1", opts)
		if err != nil {
			t.Fatalf("ListMessagePage(%s) error = %v", name, err)
		}
		assertClean("ListMessagePage "+name, page.Messages)
		assertClean("ListMessagePage "+name+" refreshed", page.Refreshed)
		assertClean("ListMessagePage "+name+" sources", page.Sources)
	}

	outline, err := svc.MessageOutline("room-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range outline {
		if _, ok := hidden[item.ID]; ok {
			t.Fatalf("MessageOutline exposes the outbox row %s", item.ID)
		}
	}

	thread, err := svc.GetThread("room-1", root.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertClean("GetThread context", thread.Context)
	assertClean("GetThread replies", thread.Replies)
	if len(thread.Context) != 1 || thread.Context[0].ID != root.ID {
		t.Fatalf("thread context = %+v, want only the root", thread.Context)
	}

	// Room() is the presented view, so count the hidden rows through the outbox.
	if pending := svc.PendingOutboxMessages(); len(pending) != 2 {
		t.Fatalf("fixture should hold exactly two pending rows, got %+v", pending)
	}
}

// A deferred row joins the transcript where the turn starts, not where the user
// typed it. Position and timestamp have to move together because readers sort
// by one or the other.
func TestMarkMessageDeliveredMovesTheRowToTheDeliveryPoint(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []Room{{ID: "room-1", Title: "Ops", Members: []string{"user-admin"}}},
	})
	first, err := svc.CreateMessage(CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "first"})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := svc.CreateMessage(CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "typed second", DeferDelivery: true})
	if err != nil {
		t.Fatal(err)
	}
	// Space the timestamps so a row that kept its original CreatedAt would be
	// distinguishable from one stamped at delivery.
	time.Sleep(2 * time.Millisecond)
	// The reply to `first` lands while `queued` is still waiting.
	reply, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room-1", SenderID: "user-admin", MessageID: "reply-1", Content: "answer to first"})
	if err != nil {
		t.Fatal(err)
	}
	if !reply.CreatedAt.After(queued.CreatedAt) {
		t.Fatal("fixture: reply should be newer than the queued row's original timestamp")
	}

	delivered, changed, err := svc.MarkMessageDelivered("room-1", queued.ID)
	if err != nil || !changed {
		t.Fatalf("MarkMessageDelivered() changed=%v err=%v", changed, err)
	}
	if delivered.Pending {
		t.Fatal("delivered row is still pending")
	}
	if delivered.CreatedAt.Before(reply.CreatedAt) {
		t.Fatalf("delivered row kept its original timestamp %v, want at or after the reply %v", delivered.CreatedAt, reply.CreatedAt)
	}

	messages, err := svc.ListMessages("room-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{first.ID, reply.ID, queued.ID}
	if len(messages) != len(want) {
		t.Fatalf("history = %+v, want %v", messages, want)
	}
	for i, id := range want {
		if messages[i].ID != id {
			t.Fatalf("history order = %v, want %v", messageIDs(messages), want)
		}
	}
	page, err := svc.ListMessagePage("room-1", MessagePageOptions{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range want {
		if page.Messages[i].ID != id {
			t.Fatalf("paged order = %v, want %v", messageIDs(page.Messages), want)
		}
	}
}

func messageIDs(messages []Message) []string {
	ids := make([]string, 0, len(messages))
	for _, message := range messages {
		ids = append(ids, message.ID)
	}
	return ids
}

// The transcript hides a pending row, so the attachment surface has to hide it
// too. The blob still has to stay referenced, or garbage collection could drop
// the file before the row is delivered.
func TestPendingAttachmentsStayOutOfTheRoomListButStayReferenced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms: []Room{{ID: "room-1", Title: "Ops", Members: []string{"user-admin"}, Messages: []Message{
			{ID: "sent", SenderID: "user-admin", Content: "sent", Attachments: []MessageAttachment{{ID: "att-sent", Name: "sent.md"}}},
			{ID: "queued", SenderID: "user-admin", Content: "queued", Pending: true, Attachments: []MessageAttachment{{ID: "att-queued", Name: "queued.md"}}},
		}}},
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}

	list, err := svc.ListRoomAttachments("room-1", apitypes.RoomAttachmentListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || list.Items[0].ID != "att-sent" {
		t.Fatalf("attachment list exposes the pending row: %+v", list.Items)
	}

	svc.mu.RLock()
	room := svc.rooms["room-1"]
	svc.mu.RUnlock()
	if !roomReferencesAttachment(room, "att-queued") {
		t.Fatal("pending attachment lost its reference; the blob could be collected before delivery")
	}

	if _, changed, err := svc.MarkMessageDelivered("room-1", "queued"); err != nil || !changed {
		t.Fatalf("MarkMessageDelivered() changed=%v err=%v", changed, err)
	}
	list, err = svc.ListRoomAttachments("room-1", apitypes.RoomAttachmentListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 2 {
		t.Fatalf("delivered attachment did not appear: %+v", list.Items)
	}
}

// A snapshot written by an older build can still carry a pending row. Loading it
// must not put an undelivered message back into thread context, because that
// context is what a turn reads.
func TestThreadSnapshotWithAPendingRowIsFilteredOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []Room{{ID: "room-1", Title: "Ops", Members: []string{"user-admin"}}},
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := svc.CreateMessage(CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "thread root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartThread(StartThreadRequest{RoomID: "room-1", RootMessageID: root.ID}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := json.Marshal(persistedThreadContext{
		RootMessageID: root.ID,
		Context: []Message{
			{ID: root.ID, SenderID: "user-admin", Content: "thread root"},
			{ID: "never-sent", SenderID: "user-admin", Content: "still in the outbox", Pending: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(threadContextPath(path, "room-1", root.ID), snapshot, 0o644); err != nil {
		t.Fatal(err)
	}

	restarted, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := restarted.GetThread("room-1", root.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range thread.Context {
		if message.Pending || message.ID == "never-sent" {
			t.Fatalf("snapshot handed an undelivered message to the thread context: %+v", thread.Context)
		}
	}
	if len(thread.Context) != 1 || thread.Context[0].ID != root.ID {
		t.Fatalf("thread context = %+v, want only the root", thread.Context)
	}
}

// The clear keeps a root that a deferred reply still points at, and rebuilds its
// snapshot in memory. The on-disk snapshot has to follow, or a restart would
// read the cleared context back in; a root the clear dropped must lose its file.
func TestClearKeepsThreadSnapshotsOnDiskInStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []Room{{ID: "room-1", Title: "Ops", Members: []string{"user-admin"}}},
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := svc.CreateMessage(CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "kept root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartThread(StartThreadRequest{RoomID: "room-1", RootMessageID: kept.ID}); err != nil {
		t.Fatal(err)
	}
	dropped, err := svc.CreateMessage(CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "dropped root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartThread(StartThreadRequest{RoomID: "room-1", RootMessageID: dropped.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateMessage(CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "surrounding", DeferDelivery: true,
		RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: kept.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClearRoomMessages("room-1"); err != nil {
		t.Fatal(err)
	}

	keptFile := threadContextPath(path, "room-1", kept.ID)
	if _, err := os.Stat(keptFile); err != nil {
		t.Fatalf("retained root lost its snapshot file: %v", err)
	}
	if _, err := os.Stat(threadContextPath(path, "room-1", dropped.ID)); !os.IsNotExist(err) {
		t.Fatalf("dropped root kept a stale snapshot file: %v", err)
	}

	restarted, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := restarted.GetThread("room-1", kept.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range thread.Context {
		if message.ID != kept.ID {
			t.Fatalf("cleared context came back after restart: %+v", thread.Context)
		}
	}
	if _, err := restarted.GetThread("room-1", dropped.ID); err == nil {
		t.Fatal("dropped thread came back after restart")
	}
}
