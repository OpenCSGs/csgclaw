package source

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

func TestDeliveryJournalReportsOnlyUnfinishedEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery-journal.json")
	journal := newDeliveryJournal(path)

	journal.track("pt-a", "user-a", im.ParticipantEvent{MessageID: "msg-1", RoomID: "room-1", Text: "hello"})
	journal.track("pt-b", "user-b", im.ParticipantEvent{MessageID: "msg-2", RoomID: "room-1", Text: "world"})
	journal.clear("msg-1")

	entries := newDeliveryJournal(path).load()
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if entries[0].Event.MessageID != "msg-2" || entries[0].ParticipantID != "pt-b" {
		t.Fatalf("unexpected entry: %+v", entries[0])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("journal file should be removed after load, stat err = %v", err)
	}
}

func TestDeliveryJournalCapKeepsNewest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery-journal.json")
	journal := newDeliveryJournal(path)
	for i := 0; i < maxDeliveryJournalEntries+5; i++ {
		id := "msg-" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26))
		journal.track("pt-a", "user-a", im.ParticipantEvent{MessageID: id})
	}
	entries := newDeliveryJournal(path).load()
	if len(entries) != maxDeliveryJournalEntries {
		t.Fatalf("entries = %d, want %d", len(entries), maxDeliveryJournalEntries)
	}
}

func TestDeliveryJournalIgnoresCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery-journal.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if entries := newDeliveryJournal(path).load(); len(entries) != 0 {
		t.Fatalf("corrupt journal returned %d entries", len(entries))
	}
}

func TestReportFailurePostsAsTheAgentAndSkipsUnknownParticipants(t *testing.T) {
	participants := &mutableParticipants{items: []apitypes.Participant{{ID: "pt-x", UserID: "user-x"}}}
	src := &Source{participants: participants}
	var gotRoom, gotSender, gotContent string
	calls := 0
	src.SetFailurePoster(func(roomID, senderID, content string) error {
		calls++
		gotRoom, gotSender, gotContent = roomID, senderID, content
		return nil
	})

	src.reportFailure("pt-x", "room-1", "这条消息没有跑完")
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if gotRoom != "room-1" || gotSender != "user-x" || gotContent == "" {
		t.Fatalf("unexpected notice: room=%q sender=%q content=%q", gotRoom, gotSender, gotContent)
	}

	src.reportFailure("pt-missing", "room-1", "这条消息没有跑完")
	if calls != 1 {
		t.Fatalf("unknown participant must not post, calls = %d", calls)
	}
	src.reportFailure("pt-x", "", "这条消息没有跑完")
	if calls != 1 {
		t.Fatalf("empty room must not post, calls = %d", calls)
	}
}

// Records created by the newer participant API keep only the channel user
// ref; the notice must still resolve it to a sender id.
func TestReportFailureFallsBackToChannelUserRef(t *testing.T) {
	participants := &mutableParticipants{items: []apitypes.Participant{{
		ID:              "pt-y",
		Channel:         "csgclaw",
		ChannelUserRef:  "user-y",
		ChannelUserKind: "local_user_id",
	}}}
	src := &Source{participants: participants}
	var gotSender string
	calls := 0
	src.SetFailurePoster(func(roomID, senderID, content string) error {
		calls++
		gotSender = senderID
		return nil
	})

	src.reportFailure("pt-y", "room-1", "这条消息没有跑完")
	if calls != 1 || gotSender != "user-y" {
		t.Fatalf("calls = %d, sender = %q, want 1 / user-y", calls, gotSender)
	}
}

// The participant table is not hydrated yet when Start runs; a journal entry
// that recorded its recipient must still produce a notice.
func TestRecoverInterruptedUsesRecordedRecipientBeforeParticipantsLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery-journal.json")
	journal := newDeliveryJournal(path)
	journal.track("pt-a", "user-a", im.ParticipantEvent{MessageID: "msg-1", RoomID: "room-1", Text: "hello"})

	src := &Source{participants: &mutableParticipants{}}
	src.SetDeliveryJournal(path)
	var gotRoom, gotSender, gotContent string
	calls := 0
	src.SetFailurePoster(func(roomID, senderID, content string) error {
		calls++
		gotRoom, gotSender, gotContent = roomID, senderID, content
		return nil
	})

	src.recoverInterrupted()
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if gotRoom != "room-1" || gotSender != "user-a" {
		t.Fatalf("unexpected notice: room=%q sender=%q", gotRoom, gotSender)
	}
	if !strings.Contains(gotContent, "进程重启") {
		t.Fatalf("notice content = %q, want restart wording", gotContent)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("journal should be drained, stat err = %v", err)
	}
}
