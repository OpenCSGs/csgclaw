package im

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPreviewSkipsPendingAndOnlyIncludesSummary(t *testing.T) {
	b := projectionFixture(1, 1)
	room := &b.Rooms[0]
	room.Threads = nil
	base := time.Unix(1800000000, 0)
	room.Messages = []Message{{ID: "one", SenderID: AdminUserID, CreatedAt: base, Content: strings.Repeat("好", 512), Metadata: map[string]any{"tools": strings.Repeat("x", 1<<20)}}, {ID: "two", SenderID: AdminUserID, Content: "later", CreatedAt: base.Add(time.Hour), Pending: true}}
	svc := NewServiceFromBootstrap(b)
	rows := svc.ConversationPreviews(false)
	if len(rows) != 1 || rows[0].Activity.After(base) || len(rows[0].Room.Messages) != 1 {
		t.Fatalf("unexpected rows %d", len(rows))
	}
	m := rows[0].Room.Messages[0]
	if m.ID != "one" || m.Metadata != nil || len([]rune(m.Content)) != 256 {
		t.Fatalf("incorrect summary: %s", m.ID)
	}
	if body, ok := svc.MessageBody(room.ID, "one"); !ok || len([]rune(body.Content)) != 512 {
		t.Fatal("lost body")
	}
}

func TestMessageOutlinePagesPreserveHistory(t *testing.T) {
	b := projectionFixture(1, 4)
	room := &b.Rooms[0]
	room.Threads = nil
	for i := range room.Messages {
		room.Messages[i].RelatesTo = nil
	}
	svc := NewServiceFromBootstrap(b)
	all, err := svc.MessageOutline(room.ID)
	if err != nil || len(all) != 4 || all[0].Preview != "Result" {
		t.Fatal(all, err)
	}
	last, err := svc.MessageOutlineBefore(room.ID, "", 2)
	if err != nil || !slices.Equal(last, all[2:]) {
		t.Fatal(last, err)
	}
	first, err := svc.MessageOutlineBefore(room.ID, last[0].ID, 2)
	if err != nil || !slices.Equal(first, all[:2]) {
		t.Fatal(first, err)
	}
}

func TestPreviewHidesInactiveDirectRooms(t *testing.T) {
	for _, state := range []string{"archived", "deleted"} {
		s := NewServiceFromBootstrap(Bootstrap{CurrentUserID: AdminUserID, Users: []User{{ID: AdminUserID}, {ID: "user-worker", AgentID: "agent-worker"}}, Rooms: []Room{{ID: "a", Members: []string{AdminUserID, "user-worker"}, IsDirect: true, Pinned: true}}})
		if len(s.ConversationPreviews(false)) != 1 {
			t.Fatal("active room missing")
		}
		s.SetAgentStateLookup(func(u User) string {
			if u.ID == "user-worker" {
				return state
			}
			return ""
		})
		if len(s.ConversationPreviews(false)) != 0 || len(s.ListRooms()) != 0 {
			t.Fatalf("visible %s agent", state)
		}
	}
}
