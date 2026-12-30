package api

import (
	"strings"
	"testing"

	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

func TestScionRequestReportWithoutIssue(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	request := func(text string) im.Message {
		t.Helper()
		m, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: text})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	handoff := func(source, actor, target string) im.Message {
		t.Helper()
		in := scionWorkInput{Operation: "handoff", SourceID: source, Branch: "work", Revision: remote.branches["work"], MentionIDs: []string{target}, Body: "Check version"}
		m, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
		if err != nil {
			t.Fatal(err)
		}
		if results := m.([]scionHandoffResult); len(results) != 1 || results[0].Status != "sent" {
			t.Fatalf("handoff %+v", m)
		}
		r, _ := h.im.Room(room.ID)
		return r.Messages[len(r.Messages)-1]
	}
	first := request("Check release")
	assignment := handoff(first.ID, "manager", "qa")
	second := request("A different task on the same revision")
	result := handoff(assignment.ID, "qa", "manager")
	if result.RelatesTo != nil || result.Metadata[im.ScionRequestKey] != first.ID {
		t.Fatal("handoff changed request", result)
	}
	worker, err := h.im.DeliverMessage(im.DeliverMessageRequest{RoomID: room.ID, SenderID: "qa", ReplySourceID: assignment.ID, Content: "Check already handed back"})
	if err != nil || worker.RelatesTo != nil || !im.IsAgentActivityMessage(worker) {
		t.Fatal("worker recap should stay private after handoff", err)
	}
	ctx := h.sceneEvent(room, roomtask.TurnContextRequest{ParticipantID: "manager", SourceID: result.ID})
	if ctx["requester"].(map[string]any)["message_id"] != first.ID || ctx["reply_target"].(map[string]any)["thread_root_id"] != nil {
		t.Fatal("wrong requester or thread in turn context")
	}
	h.scionRooms.connect = nil // Main-chat delivery must not require a repository session.
	in := scionWorkInput{Operation: "report", SourceID: result.ID, Body: "Verified the published branch.", Outcome: "summary"}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", in, false); err == nil {
		t.Fatal("non-coordinator reported")
	}
	send := func() im.Message {
		t.Helper()
		got, err := h.scionConversation(t.Context(), room.ID, "manager", in, false)
		if err != nil {
			t.Fatal(err)
		}
		m := got.(im.Message)
		if m.ID == "" || m.RelatesTo != nil || len(m.Mentions) != 1 || m.Mentions[0].ID != first.SenderID {
			t.Fatal("not a main-chat receipt", m)
		}
		return m
	}
	in.Outcome = "needs_attention"
	pending := send()
	in.Outcome = "summary"
	final := send()
	in.Body = "Duplicate after retry"
	if pending.ID == final.ID || send().ID != final.ID || !strings.Contains(send().Content, "Verified") {
		t.Fatal("report not idempotent")
	}
	dup, err := h.im.DeliverMessage(im.DeliverMessageRequest{RoomID: room.ID, SenderID: "manager", Content: "Already reported", ReplySourceID: result.ID, MessageID: "turn-final"})
	if err != nil || !im.IsAgentActivityMessage(dup) {
		t.Fatal("automatic final duplicated explicit report", err)
	}
	in.SourceID = second.ID
	if send().ID == final.ID {
		t.Fatal("independent task suppressed")
	}
	for _, bad := range []scionWorkInput{
		{Operation: "report", Outcome: "merged", SourceID: result.ID, Body: "merged"},
		{Operation: "report", Outcome: "summary", SourceID: "unknown", Body: "unknown"},
	} {
		if _, err := h.scionConversation(t.Context(), room.ID, "manager", bad, false); err == nil {
			t.Fatal("invalid report accepted")
		}
	}
}
