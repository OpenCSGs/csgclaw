package im

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRestartReportsOnlyUnconfirmedHumanDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	const peer = "user-worker"
	state := Bootstrap{CurrentUserID: AdminUserID, Users: []User{{ID: AdminUserID, Role: "admin"}, {ID: peer, Role: "worker", AgentID: "agent-worker"}}, Rooms: []Room{{ID: "a", IsDirect: true, Members: []string{AdminUserID, peer}}}}
	if err := SaveBootstrap(path, state); err != nil {
		t.Fatal(err)
	}
	open := func() *Service {
		svc, err := NewServiceFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	send := func(content string) Message {
		m, _, err := svc.CreateMessageOnce(CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: content, ClientMessageID: content, DiagnosticStart: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	sent := send("first")
	_, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "a", SenderID: peer, MessageID: "started", Content: "partial", Metadata: map[string]any{"csgclaw": map[string]any{"source_message_id": sent.ID, "turn_progress": map[string]any{"status": "running", "id": "turn"}}}})
	if err != nil {
		t.Fatal(err)
	}
	queued := send("second")
	if m, _, err := svc.CreateMessageOnce(CreateMessageRequest{RoomID: "a", SenderID: AdminUserID, Content: "pending", ClientMessageID: "pending", DiagnosticStart: time.Now(), DeferDelivery: true}); err != nil || !m.Pending {
		t.Fatalf("pending outbox: %v", err)
	}
	svc = open()
	if !svc.HasTurnReceipt("a", sent.ID, peer) {
		t.Fatal("lost receipt")
	}
	missing := svc.MissingDeliveryReceipts()
	if len(missing) != 1 || activitySourceID(Message{Metadata: missing[0].Metadata}) != queued.ID {
		t.Fatalf("missing=%+v, source=%+v", missing, queued)
	}
	if _, err := svc.DeliverMessage(missing[0]); err != nil {
		t.Fatal(err)
	}
	if len(open().MissingDeliveryReceipts()) != 0 {
		t.Fatal("duplicate notice on second restart")
	}
}

func TestTaskQuestionParticipant(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{Users: []User{{ID: "user-worker", AgentID: "agent-worker"}}, Rooms: []Room{{ID: "a", Members: []string{"user-worker"}, Messages: []Message{{ID: "q", SenderID: "user-worker", Metadata: map[string]any{"task_id": "task-1", "task_attempt": 2, "csgclaw": map[string]any{"delivery_kind": "task_question"}}}}}}})
	if !s.HasTaskQuestion("a", "pt-worker", "task-1", 2, time.Time{}) || s.HasTaskQuestion("a", "pt-other", "task-1", 2, time.Time{}) || s.HasTaskQuestion("a", "pt-worker", "task-1", 1, time.Time{}) {
		t.Fatal("incorrect worker or attempt identity")
	}
}
