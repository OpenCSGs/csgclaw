package im

import (
	"errors"
	"path/filepath"
	"testing"
)

func deleteTestService(t *testing.T) *Service {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin"}, {ID: "user-worker"}},
		Rooms:         []Room{{ID: "r", Members: []string{"user-admin", "user-worker"}}},
	}); err != nil {
		t.Fatal(err)
	}
	service, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func deleteTestMessage(t *testing.T, service *Service, sender, content string) Message {
	t.Helper()
	message, err := service.CreateMessage(CreateMessageRequest{RoomID: "r", SenderID: sender, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func TestDeleteMessageRemovesItFromTheRoom(t *testing.T) {
	service := deleteTestService(t)
	kept := deleteTestMessage(t, service, "user-admin", "留下")
	target := deleteTestMessage(t, service, "user-admin", "删掉")

	room, deleted, err := service.DeleteMessage("r", target.ID, "user-worker")
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if deleted.ID != target.ID || deleted.Content != "删掉" {
		t.Fatalf("deleted = %+v", deleted)
	}
	if len(room.Messages) != 1 || room.Messages[0].ID != kept.ID {
		t.Fatalf("room after delete = %+v", room.Messages)
	}
	// The message is gone, not hidden: a reader that reloads sees one message.
	reloaded, err := NewServiceFromPath(service.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Reload(); err != nil {
		t.Fatal(err)
	}
	persisted, _ := reloaded.Room("r")
	if len(persisted.Messages) != 1 || persisted.Messages[0].ID != kept.ID {
		t.Fatalf("persisted = %+v", persisted.Messages)
	}
	// Sequences of surviving messages do not move under the unread cursors.
	if persisted.Messages[0].RoomSequence != kept.RoomSequence {
		t.Fatalf("kept room sequence changed: %d -> %d", kept.RoomSequence, persisted.Messages[0].RoomSequence)
	}
}

func TestDeleteMessageRefusesThreadRootWithReplies(t *testing.T) {
	service := deleteTestService(t)
	root := deleteTestMessage(t, service, "user-admin", "根消息")
	reply, err := service.CreateMessage(CreateMessageRequest{
		RoomID:    "r",
		SenderID:  "user-worker",
		Content:   "回复",
		RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: root.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = service.DeleteMessage("r", root.ID, "user-worker")
	var referenced *MessageReferencedError
	if !errors.As(err, &referenced) {
		t.Fatalf("err = %v", err)
	}
	if referenced.Reason == "" {
		t.Fatal("reason must name the reference")
	}
	room, _ := service.Room("r")
	if len(room.Messages) != 1 || len(room.Threads) != 1 {
		t.Fatalf("refused delete still changed the room: messages=%+v threads=%+v", room.Messages, room.Threads)
	}
	// A reply belongs to its thread, so deleting it from the transcript alone
	// would leave a copy behind. This path refuses rather than editing threads.
	_, _, err = service.DeleteMessage("r", reply.ID, "user-admin")
	var replyErr *MessageReferencedError
	if !errors.As(err, &replyErr) {
		t.Fatalf("reply delete err = %v", err)
	}
	room, _ = service.Room("r")
	if len(room.Messages) != 1 || len(room.Threads) != 1 {
		t.Fatalf("room changed after refused reply delete: messages=%+v threads=%+v", room.Messages, room.Threads)
	}
}

func TestDeleteMessageRefusesMessageOthersPointAt(t *testing.T) {
	service := deleteTestService(t)
	target := deleteTestMessage(t, service, "user-admin", "被引用")
	_, err := service.CreateMessage(CreateMessageRequest{
		RoomID:   "r",
		SenderID: "user-worker",
		Content:  "引用它",
		Metadata: map[string]any{"reply_to": target.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = service.DeleteMessage("r", target.ID, "user-worker")
	var referenced *MessageReferencedError
	if !errors.As(err, &referenced) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeleteMessageRefusesOwnMessageAndUnknownID(t *testing.T) {
	service := deleteTestService(t)
	own := deleteTestMessage(t, service, "user-worker", "自己发的")

	if _, _, err := service.DeleteMessage("r", own.ID, "user-worker"); err == nil {
		t.Fatal("actor deleted its own message")
	}
	if _, _, err := service.DeleteMessage("r", "msg-missing", "user-worker"); !errors.Is(err, ErrMessageNotFound) {
		t.Fatalf("unknown message err = %v", err)
	}
	if _, _, err := service.DeleteMessage("room-missing", own.ID, "user-worker"); !errors.Is(err, ErrRoomNotFound) {
		t.Fatalf("unknown room err = %v", err)
	}
}
