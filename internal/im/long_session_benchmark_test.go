package im

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func BenchmarkLongSession(b *testing.B) {
	for _, size := range []int{100, 10000} {
		for _, edit := range []bool{false, true} {
			b.Run(fmt.Sprintf("messages=%d/update=%v", size, edit), func(b *testing.B) {
				path := filepath.Join(b.TempDir(), "state.json")
				room := Room{ID: "room", Members: []string{AdminUserID}}
				for i := range size {
					room.Messages = append(room.Messages, Message{ID: fmt.Sprintf("history-%d", i), SenderID: AdminUserID, Content: strings.Repeat("x", 512), CreatedAt: time.Unix(1700000000+int64(i), 0).UTC()})
				}
				if err := SaveBootstrap(path, Bootstrap{Rooms: []Room{room}}); err != nil {
					b.Fatal(err)
				}
				s, err := NewServiceFromPath(path)
				if err != nil {
					b.Fatal(err)
				}
				req := DeliverMessageRequest{RoomID: room.ID, SenderID: AdminUserID, Content: "start"}
				if edit {
					req.MessageID = "progress"
				}
				if _, err = s.DeliverMessage(req); err != nil {
					b.Fatal(err)
				}
				n := 0
				b.ReportAllocs()
				for b.Loop() {
					n++
					req.Content = fmt.Sprint("content-", n)
					if _, err := s.DeliverMessage(req); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkFourRoomBatch(b *testing.B) {
	state := Bootstrap{}
	for j := range 4 {
		room := Room{ID: fmt.Sprint("room-", j), Members: []string{AdminUserID}}
		for i := range 10000 {
			room.Messages = append(room.Messages, Message{ID: fmt.Sprint(i), SenderID: AdminUserID, Content: strings.Repeat("x", 512), CreatedAt: time.Unix(int64(i+1700000000), 0)})
		}
		state.Rooms = append(state.Rooms, room)
	}
	path := filepath.Join(b.TempDir(), "state.json")
	if err := SaveBootstrap(path, state); err != nil {
		b.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		b.Fatal(err)
	}
	send := func(id string) {
		_, err := s.CreateMessage(CreateMessageRequest{RoomID: id, SenderID: AdminUserID, Content: "new"})
		if err != nil {
			b.Error(err)
		}
	}
	for i := range 4 {
		send(state.Rooms[i].ID)
	}
	b.ReportAllocs()
	for b.Loop() {
		var wg sync.WaitGroup
		for i := range 4 {
			wg.Go(func() { send(state.Rooms[i].ID) })
		}
		wg.Wait()
	}
}

// The UI supplies a client ID on each send, including first attempts.
// Time the lookup separately from the durability barrier.
func BenchmarkLongSessionClientLookup(b *testing.B) {
	path := filepath.Join(b.TempDir(), "state.json")
	room := Room{ID: "room", Members: []string{AdminUserID}}
	for i := range 10000 {
		room.Messages = append(room.Messages, Message{ID: fmt.Sprintf("msg-%d", i), SenderID: AdminUserID, Content: "history", ClientMessageID: fmt.Sprint("key-", i), CreatedAt: time.Unix(1700000000+int64(i), 0)})
	}
	if err := SaveBootstrap(path, Bootstrap{Rooms: []Room{room}}); err != nil {
		b.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: AdminUserID, Content: "warm", ClientMessageID: "warm"}); err != nil {
		b.Fatal(err)
	}
	for _, key := range []string{"new", "key-5000", "warm"} {
		b.Run(key, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := s.MessageByClientID("room", AdminUserID, key); ok != (key != "new") {
					b.Fatal("unexpected lookup result")
				}
			}
		})
	}
}
