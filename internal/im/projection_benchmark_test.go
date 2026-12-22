package im

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each group contains a question and four replies with tool metadata.
func projectionFixture(rooms, groups int) Bootstrap {
	b := Bootstrap{CurrentUserID: AdminUserID, Users: []User{{ID: AdminUserID, Name: "Admin"}, {ID: "user-helper", Name: "Helper", Role: "agent"}}}
	start := time.Unix(1700000000, 0).UTC()
	for r := range rooms {
		room := Room{ID: fmt.Sprintf("room-%d", r), Title: "Research", Members: []string{AdminUserID, "user-helper"}}
		for group := range groups {
			root := fmt.Sprintf("m-%d", group*5)
			for j := range 5 {
				index := group*5 + j
				msg := Message{ID: fmt.Sprintf("m-%d", index), SenderID: AdminUserID, Kind: MessageKindMessage, CreatedAt: start.Add(time.Duration(index) * time.Second), Content: "Question"}
				if j == 0 {
					room.Threads = append(room.Threads, ThreadState{RootMessageID: root, CreatedAt: msg.CreatedAt})
				} else {
					msg.RelatesTo = &MessageRelation{RelType: RelationTypeThread, EventID: root}
					msg.SenderID = "user-helper"
					msg.Content = "Result"
					msg.Metadata = map[string]any{"step": map[string]any{"output": strings.Repeat("x", 512)}}
				}
				room.Messages = append(room.Messages, msg)
			}
		}
		b.Rooms = append(b.Rooms, room)
	}
	return b
}
func BenchmarkRoomProjection(b *testing.B) {
	svc := NewServiceFromBootstrap(projectionFixture(1, 400))
	b.Run("Room", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, ok := svc.Room("room-0"); !ok {
				b.Fatal("missing room")
			}
		}
	})
	b.Run("Threads", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := svc.ListThreads("room-0", ThreadListOptions{Limit: 20}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Page", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := svc.ListMessagePage("room-0", MessagePageOptions{Limit: 50}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Summary", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			svc.WorkspaceBootstrap()
		}
	})
}
func BenchmarkRoomPersistence(b *testing.B) {
	seed := projectionFixture(1, 1)
	for i := 1; i < 17; i++ {
		other := projectionFixture(1, 40).Rooms[0]
		other.ID = fmt.Sprintf("room-%d", i)
		other.Threads = nil
		for k := range other.Messages {
			other.Messages[k].RelatesTo = nil
		}
		seed.Rooms = append(seed.Rooms, other)
	}
	path := filepath.Join(b.TempDir(), "state.json")
	if err := SaveBootstrap(path, seed); err != nil {
		b.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Progress", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s.mu.Lock()
			err := s.saveMessageProjectionLocked(*s.rooms["room-0"], false)
			s.mu.Unlock()
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Send", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := s.CreateMessage(CreateMessageRequest{RoomID: "room-0", SenderID: AdminUserID, Content: "hello"}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkThreadRebuild(b *testing.B) {
	svc := NewServiceFromBootstrap(projectionFixture(1, 100))
	room := svc.rooms["room-0"]
	b.ReportAllocs()
	for b.Loop() {
		svc.rebuildThreadStatesLocked(room)
	}
}
