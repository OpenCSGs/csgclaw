package im

import (
	"context"
	"testing"

	"csgclaw/internal/apitypes"
)

func TestScionReportUsesTaskRequesterAcrossInterleavedUsers(t *testing.T) {
	s := NewService()
	s.users["user-sam"] = User{ID: "user-sam", Name: "sam", Role: "human"}
	for _, id := range []string{"lead", "qa"} {
		if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := s.CreateRoom(CreateRoomRequest{CreatorID: s.CurrentUserID(), Title: "Team", Type: apitypes.RoomTypeScion, MemberIDs: []string{"lead", "qa", "user-sam"}, CoordinatorID: "lead", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	request, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: "user-sam", Content: "Please verify"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.LinkScionIssue(room.ID, 8, request.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Different request"}); err != nil {
		t.Fatal(err)
	}
	event, err := s.DeliverEvent(DeliverEventRequest{RoomID: room.ID, SenderID: "qa", MessageID: "verify", Content: "Check the latest version", Event: &EventPayload{Key: "scion_issue_changed", TargetIDs: []string{s.ResolveUserID("lead")}}, Metadata: map[string]any{"handoff_issue": "8", "follow_up": "verify", "scion_action": "delivered"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.DeliverMessage(DeliverMessageRequest{RoomID: room.ID, SenderID: "lead", ReplySourceID: event.ID, Content: "Ready"})
	if err != nil || got.RelatesTo != nil || len(got.Mentions) != 1 || got.Mentions[0].ID != request.SenderID {
		t.Fatal("wrong requester", got.Mentions, err)
	}
	notice, err := s.DeliverEvent(DeliverEventRequest{RoomID: room.ID, SenderID: "qa", MessageID: "comment", Content: "Please confirm", Event: &EventPayload{Key: ScionIssueMentionEventKey, TargetIDs: []string{s.ResolveUserID("lead")}}, Metadata: map[string]any{ScionIssueNoticeKey: "8"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReportScionResult(room.ID, "lead", "", notice.ID, false, "Confirmed"); err != nil {
		t.Fatal(err)
	}
	s.SetScionIssueReplyWriter(func(context.Context, string, string, int, string, string) error {
		t.Fatal("main-chat report was copied to the repository")
		return nil
	})
	duplicate, err := s.DeliverMessage(DeliverMessageRequest{RoomID: room.ID, SenderID: "lead", ReplySourceID: notice.ID, Content: "Confirmed"})
	if err != nil || !IsAgentActivityMessage(duplicate) {
		t.Fatal("duplicate issue comment", err)
	}
	if _, err := s.ReportScionResult(room.ID, "lead", "", "missing", false, "Done"); err == nil {
		t.Fatal("guessed a requester")
	}
}
