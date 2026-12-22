package im

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRoomAndMessageIDsWithFrozenClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewService()
		seen := map[string]bool{}
		check := func(id, prefix string) {
			t.Helper()
			if seen[id] || !strings.HasPrefix(id, prefix) {
				t.Fatalf("duplicate or malformed ID %q", id)
			}
			seen[id] = true
		}
		start := time.Now()
		for i := range 40 {
			r, err := s.CreateRoom(CreateRoomRequest{Title: fmt.Sprint("room ", i), CreatorID: AdminUserID})
			if err != nil {
				t.Fatal(err)
			}
			check(r.ID, "room-")
			check(r.Messages[0].ID, "msg-")
			m, err := s.CreateMessage(CreateMessageRequest{RoomID: r.ID, SenderID: AdminUserID, Content: "first"})
			if err != nil {
				t.Fatal(err)
			}
			check(m.ID, "msg-")
			reply, err := s.DeliverMessage(DeliverMessageRequest{RoomID: r.ID, SenderID: AdminUserID, Content: "second"})
			if err != nil {
				t.Fatal(err)
			}
			check(reply.ID, "msg-")
			ev, err := s.DeliverEvent(DeliverEventRequest{RoomID: r.ID, SenderID: AdminUserID, Content: "event"})
			if err != nil {
				t.Fatal(err)
			}
			check(ev.ID, "msg-")
		}
		if !time.Now().Equal(start) {
			t.Fatal("test needs a fixed clock")
		}
	})
}

func TestGeneratedIDsCoexistWithLegacyIDsAndRetries(t *testing.T) {
	const oldRoom = "room-1797147471504472000"
	const oldMessage = "msg-1797147471504472001"
	path := filepath.Join(t.TempDir(), "state.json")
	original := Message{ID: oldMessage, ClientMessageID: "client-123", SenderID: AdminUserID, Content: "original", CreatedAt: time.Unix(100, 0).UTC()}
	if err := SaveBootstrap(path, Bootstrap{Rooms: []Room{{ID: oldRoom, Members: []string{AdminUserID}, Messages: []Message{original}}}}); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.DeliverMessage(DeliverMessageRequest{RoomID: oldRoom, ThreadRootID: oldMessage, SenderID: AdminUserID, Content: "new reply"})
	if err != nil {
		t.Fatal(err)
	}
	s, err = NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	got, created, err := s.CreateMessageOnce(CreateMessageRequest{RoomID: oldRoom, SenderID: AdminUserID, Content: "original", ClientMessageID: original.ClientMessageID})
	if err != nil || created || got.ID != oldMessage {
		t.Fatalf("legacy retry %q created=%v err=%v", got.ID, created, err)
	}
	thread, err := s.GetThread(oldRoom, oldMessage)
	if err != nil || len(thread.Replies) != 1 || thread.Replies[0].ID != reply.ID {
		t.Fatalf("lost legacy thread: %v", err)
	}
}
