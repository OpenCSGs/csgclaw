package im

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestPendingOutboxSurvivesReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := SaveBootstrap(path, Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []Room{{ID: "r", Members: []string{"user-admin"}}},
	}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateMessage(CreateMessageRequest{
		RoomID: "r", SenderID: "user-admin", Content: "queued", DeferDelivery: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	pending := reloaded.PendingOutboxMessages()
	if len(pending) != 1 || pending[0].Message.ID != created.ID {
		t.Fatalf("pending after reload = %+v, want %s", pending, created.ID)
	}
	if !pending[0].Message.Pending {
		t.Fatal("pending flag was lost across reload")
	}
}

func TestDeletePendingMessageNeverRemovesDeliveredRows(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms: []Room{{
			ID:      "room",
			Members: []string{"user-admin"},
			Messages: []Message{
				{ID: "pending", SenderID: "user-admin", Pending: true},
				{ID: "delivered", SenderID: "user-admin"},
			},
		}},
	})
	if _, err := svc.DeletePendingMessage("room", "delivered"); !errors.Is(err, ErrMessageNotPending) {
		t.Fatalf("DeletePendingMessage(delivered) error = %v, want ErrMessageNotPending", err)
	}
	if !svc.MessageExists("room", "delivered") {
		t.Fatal("delivered message was removed by pending cleanup")
	}
	if _, err := svc.DeletePendingMessage("room", "pending"); err != nil {
		t.Fatalf("DeletePendingMessage(pending) error = %v", err)
	}
	if svc.MessageExists("room", "pending") {
		t.Fatal("pending message was not removed")
	}
}

func TestPendingOutboxMessagesKeepUndeliveredRowsInOrder(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms: []Room{
			{
				ID: "room-b",
				Messages: []Message{
					{ID: "b-visible"},
					{ID: "b-pending-1", Pending: true},
					{ID: "b-pending-2", Pending: true},
				},
			},
			{
				ID: "room-a",
				Messages: []Message{
					{ID: "a-visible"},
					{ID: "a-pending", Pending: true},
				},
			},
		},
	})

	pending := svc.PendingOutboxMessages()
	if len(pending) != 3 {
		t.Fatalf("PendingOutboxMessages() = %+v, want three pending rows", pending)
	}
	want := []struct {
		roomID    string
		messageID string
	}{
		{"room-a", "a-pending"},
		{"room-b", "b-pending-1"},
		{"room-b", "b-pending-2"},
	}
	for i, item := range want {
		if pending[i].RoomID != item.roomID || pending[i].Message.ID != item.messageID {
			t.Fatalf("pending[%d] = %s/%s, want %s/%s", i, pending[i].RoomID, pending[i].Message.ID, item.roomID, item.messageID)
		}
	}
	if !svc.MessageExists("room-b", "b-pending-1") {
		t.Fatal("MessageExists() = false for a pending row")
	}
	if svc.MessageExists("room-b", "missing") {
		t.Fatal("MessageExists() = true for a missing row")
	}
}
