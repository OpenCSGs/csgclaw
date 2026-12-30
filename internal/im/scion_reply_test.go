package im

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"csgclaw/internal/apitypes"
)

func TestScionRepositoryLinksSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	room, err := s.CreateRoom(CreateRoomRequest{
		Title: "Repository", Type: apitypes.RoomTypeScion, CreatorID: s.CurrentUserID(), ScionRepository: "acme/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Deliver both"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.CreateMessage(CreateMessageRequest{
		RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Verify the work",
		RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: task.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkScionIssue(room.ID, 1, task.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkScionIssue(room.ID, 2, reply.ID, 0); err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Another request"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkScionIssue(room.ID, 1, other.ID, 7); err != nil {
		t.Fatal(err)
	}
	push := apitypes.ScionPendingReview{Branch: "feature", Head: "v2", ExpectedHead: "v1"}
	create := apitypes.ScionPendingReview{Branch: "other", Head: "v3", Owner: "dev", CreatedAt: 100}
	if err := s.RecordScionPendingReview(room.ID, 1, 7, "work", push); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordScionPendingReview(room.ID, 2, 0, "work", create); err != nil {
		t.Fatal(err)
	}
	restored, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]apitypes.ScionIssueLink{
		1: {ThreadRootID: task.ID, Review: 7, TargetBranch: "work", PendingReview: push},
		2: {ThreadRootID: task.ID, TargetBranch: "work", PendingReview: create},
	}
	saved, ok := restored.Room(room.ID)
	if !ok || !reflect.DeepEqual(saved.ScionIssueLinks, want) || len(saved.ScionWork) != 0 {
		t.Fatalf("restored links = %+v, work = %+v", saved.ScionIssueLinks, saved.ScionWork)
	}
	delete(saved.ScionIssueLinks, 1)
	if again, _ := restored.Room(room.ID); !reflect.DeepEqual(again.ScionIssueLinks, want) {
		t.Fatal("room snapshot shares issue links with the service")
	}
	if err := restored.RecordScionTarget(room.ID, 1, "work", "base", "saved", 7, ""); err != nil {
		t.Fatal(err)
	}
	saved, _ = restored.Room(room.ID)
	if link := saved.ScionIssueLinks[1]; link.PendingReview != (apitypes.ScionPendingReview{}) || link.Receipt != "" || link.Review != 7 {
		t.Fatalf("verified review retained pending state or claimed completion: %+v", link)
	}
}

func TestScionCoordinatorReplyMentionsHumanSender(t *testing.T) {
	s := NewService()
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := s.CreateRoom(CreateRoomRequest{
		Title: "Scion", CreatorID: s.CurrentUserID(), Type: apitypes.RoomTypeScion,
		MemberIDs: []string{"dev", "qa"}, ScionRepository: "acme/demo", CoordinatorID: "dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Review my plan"})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: "qa", Content: "Checked", RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	addressed, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), MentionID: "qa", Content: "Can you confirm?", RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: source.ID}})
	if err != nil {
		t.Fatal(err)
	}
	next := "qa"
	if _, err := s.UpdateRoom(room.ID, UpdateRoomRequest{CoordinatorID: &next}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sender, source, want string
	}{
		{"dev", source.ID, s.CurrentUserID()},
		{"qa", source.ID, ""},
		{"qa", addressed.ID, s.CurrentUserID()},
		{"dev", peer.ID, ""},
		{"dev", "", ""},
	} {
		message, err := s.DeliverMessage(DeliverMessageRequest{
			RoomID: room.ID, SenderID: tc.sender, Content: "Ready for review", ReplySourceID: tc.source,
		})
		if err != nil {
			t.Fatal(err)
		}
		wantTopic := ""
		if tc.want == "" && tc.source != "" {
			wantTopic = source.ID
		}
		if threadRootID(message) != wantTopic {
			t.Fatalf("unexpected reply scope: %+v", message.RelatesTo)
		}
		if tc.want != "" && (len(message.Mentions) != 1 || message.Mentions[0].ID != tc.want) ||
			tc.want == "" && len(message.Mentions) != 0 {
			t.Fatalf("wrong recipients for %s from %s: %+v", tc.sender, tc.source, message.Mentions)
		}
	}
}

func TestScionTaskTopicRoutesIssueNoticesAndFinalReport(t *testing.T) {
	s := NewService()
	for _, id := range []string{"lead", "dev"} {
		if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := s.CreateRoom(CreateRoomRequest{Title: "Scion", CreatorID: s.CurrentUserID(), Type: apitypes.RoomTypeScion, MemberIDs: []string{"lead", "dev"}, CoordinatorID: "lead", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	input := func(text string) Message {
		m, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: text})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first, second := input("First task"), input("Second task")
	before, _ := s.Room(room.ID)
	topic, err := s.ScionWorkTopic(room.ID, first.ID)
	if err != nil || topic != first.ID {
		t.Fatalf("work did not link to the existing request: %q %v", topic, err)
	}
	after, _ := s.Room(room.ID)
	if !reflect.DeepEqual(before.Messages, after.Messages) {
		t.Fatal("linking work created an artificial chat message")
	}
	retry, err := s.ScionWorkTopic(room.ID, first.ID)
	if err != nil || retry != topic || s.ScionReplyTopic(room.ID, second.ID) == topic {
		t.Fatal("topic isolation or reuse failed")
	}
	item := apitypes.ScionWorkItem{Number: 1, Path: "result", ThreadRootID: topic}
	if err = s.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
		t.Fatal(err)
	}
	event, err := s.DeliverEvent(DeliverEventRequest{RoomID: room.ID, SenderID: "lead", Content: "@user-dev @dev Review the evidence, including `@user-dev` in the log.", Metadata: map[string]any{ScionIssueNoticeKey: "1"}, Event: &EventPayload{Key: ScionIssueMentionEventKey, TargetIDs: []string{s.ResolveUserID("dev")}}})
	if err != nil || threadRootID(event) != topic {
		t.Fatalf("notice: %v %v", event.RelatesTo, err)
	}
	want := `<at user_id="user-dev">dev</at> Review the evidence, including ` + "`@user-dev` in the log."
	view, err := s.GetThread(room.ID, topic)
	if err != nil || len(view.Replies) != 1 || view.Replies[0].Content != want ||
		len(view.Replies[0].Mentions) != 1 || view.Replies[0].Mentions[0].ID != s.ResolveUserID("dev") {
		t.Fatalf("thread did not display exactly one real recipient: %+v %v", view.Replies, err)
	}
	notice, admitted, err := s.AdmitAutonomousNotification(room.ID, event.ID, "dev")
	if err != nil || !admitted || notice.ThreadRootID != topic {
		t.Fatalf("thread notice: %+v %v", notice, err)
	}
	var comments []string
	s.SetScionIssueReplyWriter(func(_ context.Context, roomID, actor string, number int, body, target string) error {
		if roomID != room.ID || number != 1 || actor != s.ResolveUserID("dev") || target != "" {
			t.Fatalf("wrong issue route %s %s %d %s", roomID, actor, number, target)
		}
		comments = append(comments, body)
		return nil
	})
	if !isScionInboxNotice(event) || !IsAutonomousCoordinationNotice(event) {
		t.Fatal("Scion handoff notification must stay in the inbox")
	}
	m, err := s.DeliverMessage(DeliverMessageRequest{RoomID: room.ID, SenderID: "dev", Content: "Checked", ReplySourceID: event.ID})
	if err != nil || !IsAgentActivityMessage(m) || m.Content == "Checked" || !reflect.DeepEqual(comments, []string{"Checked"}) {
		t.Fatal("expected a single issue reply and a private activity record", err)
	}
	if root, _, err := s.ScionMessageDestination(room.ID, event.ID, topic, second.ID, "dev", "Coordinate two issues"); err != nil || root.ThreadRootID != second.ID {
		t.Fatalf("could not choose a different existing message: %+v %v", root, err)
	}
	if root, _, err := s.ScionMessageDestination(room.ID, event.ID, topic, m.ID, "dev", "Coordinate two issues"); err != nil || root.ThreadRootID != topic {
		t.Fatalf("selecting a thread reply did not keep its existing topic: %+v %v", root, err)
	}
	for _, req := range []DeliverMessageRequest{
		{RoomID: room.ID, SenderID: "dev", ReplySourceID: event.ID, ThreadRootID: topic, Content: "@admin 请确认"},
		{RoomID: room.ID, SenderID: "dev", ReplySourceID: event.ID, ThreadRootID: topic, MentionID: s.CurrentUserID(), Content: "Please approve"},
	} {
		main, err := s.DeliverMessage(req)
		if err != nil || main.RelatesTo != nil || len(main.Mentions) != 1 || main.Mentions[0].ID != s.CurrentUserID() || len(comments) != 1 {
			t.Fatalf("human reply misrouted: %+v %v", main, err)
		}
	}
	if _, err = s.ReportScionResult(room.ID, "dev", topic, event.ID, false, "Done"); err == nil {
		t.Fatal("member sent coordinator report")
	}
	final, err := s.ReportScionResult(room.ID, "lead", topic, event.ID, false, "Done")
	if err != nil || threadRootID(final) != "" || len(final.Mentions) != 1 || final.Mentions[0].ID != s.CurrentUserID() {
		t.Fatal("missing requester on final top-level report", err)
	}
}

// Six producer/reviewer pairs share one discussion root while each pair works
// on a different issue. Both the inbox and the automatic answer must preserve
// that distinction even with simultaneous deliveries and cross-references.
func TestScionParallelIssueRepliesInSharedTopic(t *testing.T) {
	s := NewService()
	members := []string{"lead"}
	for i := 1; i <= 6; i++ {
		members = append(members, fmt.Sprintf("research-%d", i), fmt.Sprintf("review-%d", i))
	}
	for _, id := range members {
		if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := s.CreateRoom(CreateRoomRequest{Title: "Research", CreatorID: s.CurrentUserID(), Type: apitypes.RoomTypeScion, MemberIDs: members, CoordinatorID: "lead", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	request, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Compare the observations"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	written := make(chan int, 6)
	s.SetScionIssueReplyWriter(func(_ context.Context, _ string, actor string, issue int, body, target string) error {
		if actor != s.ResolveUserID(fmt.Sprintf("research-%d", issue)) || target != s.ResolveUserID(fmt.Sprintf("review-%d", issue)) || body != "Check the evidence against #99." {
			return fmt.Errorf("incorrect issue handoff: #%d %s %s %q", issue, actor, target, body)
		}
		written <- issue
		return nil
	})
	for issue := 1; issue <= 6; issue++ {
		producer := fmt.Sprintf("research-%d", issue)
		if err := s.RecordScionWork(room.ID, room.ScionRepository, apitypes.ScionWorkItem{Number: issue, Path: fmt.Sprintf("data/%d", issue), ThreadRootID: request.ID}); err != nil {
			t.Fatal(err)
		}
		event, err := s.DeliverEvent(DeliverEventRequest{RoomID: room.ID, SenderID: "lead", Content: "Check your observations", Metadata: map[string]any{ScionIssueNoticeKey: strconv.Itoa(issue)}, Event: &EventPayload{Key: ScionIssueMentionEventKey, TargetIDs: []string{s.ResolveUserID(producer)}}})
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, admitted, err := s.AdmitAutonomousNotification(room.ID, event.ID, producer); err != nil || !admitted {
				t.Errorf("missing issue #%d notification: %v", issue, err)
				return
			}
			msg, err := s.DeliverMessage(DeliverMessageRequest{RoomID: room.ID, SenderID: producer, ReplySourceID: event.ID, Content: fmt.Sprintf("@review-%d Check the evidence against #99.", issue)})
			if err != nil || !IsAgentActivityMessage(msg) {
				t.Errorf("issue #%d answer leaked to chat: %v", issue, err)
			}
		}()
	}
	wg.Wait()
	close(written)
	seen := map[int]bool{}
	for issue := range written {
		seen[issue] = true
	}
	if len(seen) != 6 {
		t.Fatalf("replied to issues %v", seen)
	}
}

func TestScionRoutingLeavesOtherRoomModesAlone(t *testing.T) {
	s := NewService()
	for _, room := range []Room{
		{ID: "direct", IsDirect: true, ScionRepository: "acme/demo"},
		{ID: "on-demand", Type: apitypes.RoomTypeOnDemand, ScionRepository: "acme/demo"},
		{ID: "roundtable", Type: apitypes.RoomTypeAutonomous},
		{ID: "old"},
	} {
		s.rooms[room.ID] = &room
		if _, handled, err := s.ScionMessageDestination(room.ID, "", "", "missing", "", ""); handled || err != nil {
			t.Fatalf("%s unexpectedly uses Scion routing: %v", room.ID, err)
		}
	}
}

func TestScionOlderWorkspaceGuideUsesCurrentRouting(t *testing.T) {
	s := NewService()
	room := Room{ID: "existing", Type: apitypes.RoomTypeScion, ScionRepository: "acme/demo", Locale: "zh", CollaborationGuide: repositoryGuideZH}
	s.rooms[room.ID] = &room
	for _, older := range []string{repositoryGuideZH, oldScionIssueGuideZH} {
		room.CollaborationGuide = older
		current, _ := s.Room(room.ID)
		if current.CollaborationGuide != defaultCollaborationGuide(room) || room.CollaborationGuide != older {
			t.Fatal("legacy default guide was stale or persisted differently")
		}
	}
	room.CollaborationGuide = "Use verified observations."
	current, _ := s.Room(room.ID)
	if current.CollaborationGuide != room.CollaborationGuide {
		t.Fatal("custom guide changed")
	}
}

func TestScionGuideUpgradesOnlyGeneratedAssignmentRules(t *testing.T) {
	s := NewService()
	for _, tc := range []struct{ locale, prefix, handoff, oldHandoff, want string }{
		{"zh", previousScionGuideZH, scionHandoffGuideZH, previousScionHandoffGuideZH, "未指派或已指派给自己"},
		{"en", previousScionGuideEN, scionHandoffGuideEN, previousScionHandoffGuideEN, "unassigned or assigned to you"},
	} {
		room := Room{ID: "existing", Type: apitypes.RoomTypeScion, ScionRepository: "acme/demo", Locale: tc.locale}
		s.rooms[room.ID] = &room
		current := defaultCollaborationGuide(room)
		if !strings.Contains(current, tc.want) {
			t.Fatalf("missing optional assignment guidance in %s", tc.locale)
		}
		acceptanceOnly := acceptanceOnlyGuideZH
		if tc.locale == "en" {
			acceptanceOnly = acceptanceOnlyGuideEN
		}
		previousDefault := scionGuideZH + priorScionHandoffGuideZH
		if tc.locale == "en" {
			previousDefault = scionGuideEN + priorScionHandoffGuideEN
		}
		room.CollaborationGuide = previousDefault + "\n\nTeam rules."
		if got, _ := s.Room(room.ID); got.CollaborationGuide != current+"\n\nTeam rules." {
			t.Fatalf("previous default was not upgraded for %s", tc.locale)
		}
		for _, handoff := range []string{tc.handoff, tc.oldHandoff, acceptanceOnly} {
			for _, tail := range []string{"", "\n\nTeam rules.\n\nKeep this text."} {
				stored := tc.prefix + handoff + tail
				room.CollaborationGuide = stored
				got, _ := s.Room(room.ID)
				if got.CollaborationGuide != current+tail || room.CollaborationGuide != stored {
					t.Fatalf("incorrect upgrade of %s room guide", tc.locale)
				}
			}
		}
		room.CollaborationGuide = tc.prefix + "Our custom handoff instructions."
		if got, _ := s.Room(room.ID); got.CollaborationGuide != room.CollaborationGuide {
			t.Fatal("partially customized guide was overwritten")
		}
	}
}

func TestScionAgentReferenceDoesNotDispatch(t *testing.T) {
	s := NewService()
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := s.CreateRoom(CreateRoomRequest{Title: "Scion", CreatorID: s.CurrentUserID(), Type: apitypes.RoomTypeScion, MemberIDs: []string{"dev", "qa"}, ScionRepository: "acme/demo", CoordinatorID: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Review"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		content, target string
		wake            bool
	}{{"Thanks @qa", "", false}, {"Later @qa will check", "", false}, {"Check this", "qa", true}, {"@qa please check", "", true}} {
		msg, err := s.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: "dev", MentionID: tc.target, Content: tc.content, RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: root.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.AdmitAutonomousNotification(room.ID, msg.ID, "qa"); err != nil || ok != tc.wake {
			t.Fatalf("%q: %v %v", tc.content, ok, err)
		}
	}
}

func TestScionRepositoryNoticeUsesVisibleTopicAndCoalescesReminders(t *testing.T) {
	s, _, path := unreadFixture(t)
	room, err := s.CreateRoom(CreateRoomRequest{Title: "Blog", CreatorID: "admin", Type: apitypes.RoomTypeScion, MemberIDs: []string{"dev", "qa"}, CoordinatorID: "dev", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	root := unreadSend(t, s, room.ID, "admin", "Build a blog", "")
	for _, n := range []int{18, 19, 20} {
		if err := s.LinkScionIssue(room.ID, n, root.ID, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordScionReceipt(room.ID, 18, 5, "proof"); err != nil {
		t.Fatal(err)
	}
	notify := func(n int) Message {
		m, err := s.DeliverEvent(DeliverEventRequest{RoomID: room.ID, SenderID: "qa", Content: "Check the spec", Metadata: map[string]any{ScionIssueNoticeKey: strconv.Itoa(n)}, Event: &EventPayload{Key: ScionIssueMentionEventKey, TargetIDs: []string{s.ResolveUserID("dev")}}})
		if err != nil || threadRootID(m) != root.ID {
			t.Fatal("wrong conversation", err)
		}
		return m
	}
	first, second := notify(19), notify(20)
	n := unreadAdmit(t, s, room.ID, first.ID, "dev", true)
	if n.ThreadRootID != root.ID || len(n.ScionMentions) != 2 {
		t.Fatalf("expected both reminders on one notification: %+v", n)
	}
	unreadAdmit(t, s, room.ID, second.ID, "dev", false)
	restored, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := restored.Room(room.ID)
	if got.ScionIssueLinks[18].Receipt != "proof" || got.ScionIssueLinks[18].Review != 5 {
		t.Fatal("lost delivery proof after restart")
	}
}

func TestScionLegacyTopicLinksAndGuide(t *testing.T) {
	room := Room{ID: "legacy", Type: apitypes.RoomTypeScion, Locale: "zh", ScionRepository: "acme/demo", ScionIssueLinks: map[int]apitypes.ScionIssueLink{18: {ThreadRootID: "request"}, 24: {ThreadRootID: "notice"}, 26: {ThreadRootID: "next"}}}
	room.Messages = []Message{{ID: "request"}, {ID: "notice", Metadata: map[string]any{ScionIssueNoticeKey: "18"}}, {ID: "next", Metadata: map[string]any{ScionIssueNoticeKey: "24"}}}
	if got := scionLinkedTopic(&room, 26); got != "request" {
		t.Fatal("failed to recover legacy comment chain", got)
	}
	room.ScionIssueLinks[18] = apitypes.ScionIssueLink{ThreadRootID: "next"}
	if got := scionWorkTopic(&room, "notice"); got != "" {
		t.Fatal("cycle selected an inbox notice as a visible topic")
	}
	room.CollaborationGuide = scionGuideZH + unversionedScionHandoffGuideZH + "\n\nTeam instructions."
	if scionCollaborationGuide(room) != defaultCollaborationGuide(room)+"\n\nTeam instructions." {
		t.Fatal("lost team-specific guidance")
	}
}

func TestScionRemoteGuidePreservesTeamInstructions(t *testing.T) {
	for locale, previous := range map[string]string{"zh": copyFirstGuideZH, "en": copyFirstGuideEN} {
		const custom = "\n\nTeam-specific test policy"
		room := Room{Type: apitypes.RoomTypeScion, Locale: locale, ScionRepository: "acme/demo", CollaborationGuide: previous + custom}
		if got := scionCollaborationGuide(room); got != defaultCollaborationGuide(room)+custom || !strings.Contains(got, "room_scion_call") {
			t.Fatal(got)
		}
		room.CollaborationGuide = "Use the release checklist."
		if got := scionCollaborationGuide(room); got != room.CollaborationGuide {
			t.Fatal(got)
		}
	}
}
