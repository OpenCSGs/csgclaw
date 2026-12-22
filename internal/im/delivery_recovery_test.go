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
