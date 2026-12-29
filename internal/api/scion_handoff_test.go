package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

func TestScionDirectMentionCanClaimExistingUnassignedIssue(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Existing issue", CreatorID: "admin", Type: apitypes.RoomTypeScion,
		MemberIDs: []string{"dev", "manager"}, CoordinatorID: "manager", ScionRepository: "acme/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &testScion{nativeClaims: true, branches: map[string]string{"trunk": strings.Repeat("a", 66)}, issues: map[int]scionIssue{
		1: {Number: 1, State: "open", Lane: "ready", Title: "Write the requirements"},
	}}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", MentionID: "dev", Content: "Please complete #1."})
	if err != nil {
		t.Fatal(err)
	}
	if _, admitted, err := h.im.AdmitAutonomousNotification(room.ID, msg.ID, "dev"); err != nil || !admitted {
		t.Fatalf("direct mention did not reach the member: %v", err)
	}
	if remote.claims != 0 {
		t.Fatal("a mention alone claimed work")
	}
	claim := scionWorkInput{Operation: "claim", Number: 1, SourceID: msg.ID}
	if _, err := h.scionConversation(t.Context(), room.ID, h.agentPlatformParticipant("agent-dev"), claim, false); err != nil {
		t.Fatal(err)
	}
	got := remote.issues[1]
	if remote.claims != 1 || got.Claim == nil || got.Claim.Agent != h.scionRoomAgentID("dev") || len(got.Assignees) != 0 || len(got.Comments) != 0 {
		t.Fatalf("unexpected issue after a direct claim: %+v", got)
	}
}

func TestScionHandoffFromIssueCommentPostsOnceInOriginalTaskTopic(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.registerAppRoomTools("agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Scion", CreatorID: "admin", Type: apitypes.RoomTypeScion, MemberIDs: []string{"dev", "qa", "manager"}, CoordinatorID: "manager", ScionRepository: "user/acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	input := func(text string) im.Message {
		msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: text})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	original, other := input("Research report"), input("Unrelated request")
	remote := &testScion{issues: map[int]scionIssue{}, deps: map[int][]int{}, files: map[string]string{}, branches: map[string]string{"trunk": strings.Repeat("a", 66)}, nativeClaims: true}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	work := func(actor string, in scionWorkInput) any {
		t.Helper()
		out, err := h.scionConversation(context.Background(), room.ID, actor, in, false)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	epic := work("manager", scionWorkInput{Operation: "create", Kind: "epic", Title: "Research", SourceID: original.ID}).(scionIssue)
	if len(epic.Paths) != 0 || epic.Kind != "epic" {
		t.Fatalf("epic: %+v", epic)
	}
	child := scionWorkInput{Operation: "create", Kind: "feature", Title: "Collect evidence", Path: "sources.md", OwnerID: "dev", SourceID: original.ID, Parent: epic.Number}
	item := work("manager", child).(scionIssue)
	if work("manager", child).(scionIssue).Number != item.Number || len(item.Paths) != 0 || len(item.Assignees) != 1 || item.Assignees[0] != h.scionRoomAgentID("dev") || item.Kind != "feature" || item.Parent != epic.Number {
		t.Fatalf("assignment or hierarchy lost: %+v %+v", item, remote.issues)
	}
	next := work("manager", scionWorkInput{Operation: "create", Title: "Verify", Path: "report.md", SourceID: original.ID, Parent: epic.Number, Blockers: []int{item.Number}}).(scionIssue)
	if next.Kind != "task" || len(next.Assignees) != 0 || len(remote.deps[next.Number]) != 1 || remote.deps[next.Number][0] != item.Number {
		t.Fatalf("incorrect prerequisite: %+v", remote.deps)
	}
	if _, err := h.scionConversation(context.Background(), room.ID, "manager", scionWorkInput{Operation: "close", Number: epic.Number}, false); err == nil {
		t.Fatal("closed epic before children were accepted")
	}
	for _, op := range []string{"claim", "claim", "progress", "progress", "deliver", "deliver", "close", "close"} {
		work("dev", scionWorkInput{Operation: op, Number: item.Number, Stage: "test", Progress: "Verified", Path: "sources.md", Content: "Evidence", Outcome: "branch_only"})
	}
	saved, _ := h.im.Room(room.ID)
	if len(saved.ScionWork) != 0 {
		t.Fatal("repository issue was persisted as room work")
	}
	var steps []string
	for _, event := range saved.Messages {
		if event.Event == nil || event.Event.Key != "scion_issue_changed" || event.Event.Title != "#2" {
			continue
		}
		action, _ := event.Metadata["scion_action"].(string)
		steps = append(steps, action)
		if action == "created" && event.Metadata["issue_assignee"] != h.resolveCSGClawParticipantUserID("dev") {
			t.Fatalf("missing assignment: %+v", event)
		}
		if event.RelatesTo != nil || len(event.Mentions) > 0 || event.CreatedAt.IsZero() {
			t.Fatalf("misrouted state event: %+v", event)
		}
		_, admitted, err := h.im.AdmitAutonomousNotification(room.ID, event.ID, "qa")
		if admitted || err != nil {
			t.Fatalf("state event woke a member: %+v %v", event, err)
		}
	}
	if strings.Join(steps, ",") != "created,claimed,test,delivered,closed" {
		t.Fatalf("expected one event for each confirmed transition: %v", steps)
	}
	body := "Verified the sources and published sources.md."
	work("dev", scionWorkInput{Operation: "comment", Number: item.Number, Body: body})
	if len(remote.issues[item.Number].Comments) != 1 {
		t.Fatal("missing evidence comment")
	}
	event, err := h.im.DeliverEvent(im.DeliverEventRequest{RoomID: room.ID, SenderID: "qa", Content: "Please check.", Metadata: map[string]any{im.ScionIssueNoticeKey: "2"}, Event: &im.EventPayload{Key: im.ScionIssueMentionEventKey, TargetIDs: []string{h.im.ResolveUserID("dev")}}})
	if err != nil {
		t.Fatal(err)
	}
	// Even a turn woken by an issue comment sends this explicitly chosen handoff to the topic.
	args := map[string]any{"room_id": room.ID, "handoff_issue": item.Number, "mention_id": "qa", "content": "Sources verified. Please start #3."}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, original.ID, event.ID); err != nil {
		t.Fatal(err)
	}
	var sent, retry im.Message
	callTaskTool(t, client, "message_send", args, &sent)
	args["content"] = "Reworded request for the same version."
	callTaskTool(t, client, "message_send", args, &retry)
	if !strings.Contains(sent.Content, "/commit/") {
		t.Fatal("missing version permalink")
	}
	if sent.ID == "" || sent.ID != retry.ID || sent.RelatesTo == nil || sent.RelatesTo.EventID != original.ID || !h.participantBridgeTargetForRoomMember("dev").matches(sent.SenderID) || !strings.Contains(sent.Content, "[#2](https://scion.opencsg.com/acme/demo/issues/2)") {
		t.Fatalf("bad visible handoff: %+v %+v", sent, retry)
	}
	thread, err := h.im.GetThread(room.ID, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	copies := 0
	for _, msg := range thread.Replies {
		if msg.ID == sent.ID {
			copies++
		}
	}
	if copies != 1 || len(remote.issues[item.Number].Comments) != 1 {
		t.Fatalf("duplicated handoff: topic copies %d, comments %+v", copies, remote.issues[item.Number].Comments)
	}
	for _, id := range []string{"qa", "manager", "admin"} {
		_, admitted, err := h.im.AdmitAutonomousNotification(room.ID, sent.ID, id)
		if err != nil || admitted != (id == "qa") {
			t.Fatalf("recipient %s: %v %v", id, admitted, err)
		}
	}
	t.Run("distinct downstream tasks retry independently", func(t *testing.T) {
		seen := map[string]bool{sent.ID: true}
		for _, id := range []string{"review-13", "verify-14"} {
			args["client_message_id"] = id
			args["content"] = "Please handle " + id
			var first, repeat im.Message
			callTaskTool(t, client, "message_send", args, &first)
			callTaskTool(t, client, "message_send", args, &repeat)
			if first.ID == "" || seen[first.ID] || first.ID != repeat.ID || !strings.Contains(first.Content, id) {
				t.Fatalf("unexpected handoff for %s: %q retry %q", id, first.ID, repeat.ID)
			}
			seen[first.ID] = true
		}
	})
	delete(args, "client_message_id")
	t.Run("assignment requires confirmed prerequisite files", func(t *testing.T) {
		source, assignment := remote.issues[item.Number], remote.issues[next.Number]
		defer func() { remote.issues[item.Number], remote.issues[next.Number] = source, assignment }()
		ready := assignment
		ready.Lane = "ready"
		if err := json.Unmarshal([]byte(`{"relations":[{"kind":"blocked_by","number":2,"state":"closed","close_reason":"completed"}]}`), &ready); err != nil {
			t.Fatal(err)
		}
		remote.issues[next.Number] = ready
		initial := map[string]any{"room_id": room.ID, "thread_root_id": original.ID, "handoff_issue": next.Number, "mention_id": "qa", "content": "Please verify"}
		missing := source
		missing.Progress = nil
		remote.issues[item.Number] = missing
		if err := h.prepareScionHandoff(context.Background(), initial, "dev"); err == nil || !strings.Contains(err.Error(), "no confirmed file revision") {
			t.Fatalf("expected revision error, got %v", err)
		}
		remote.issues[item.Number] = source
		if err := h.prepareScionHandoff(context.Background(), initial, "dev"); err != nil {
			t.Fatal(err)
		}
	})
	args["thread_root_id"] = other.ID
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, original.ID, event.ID); err == nil {
		t.Fatal("handoff escaped the current task topic")
	}
	args["thread_root_id"] = original.ID
	args["mention_id"] = "admin"
	denyTaskTool(t, client, "message_send", args)
	args["mention_id"] = "outsider"
	denyTaskTool(t, client, "message_send", args)
	args["mention_id"] = "qa"
	args["handoff_issue"] = 999
	denyTaskTool(t, client, "message_send", args)

	for _, op := range []string{"claim", "deliver", "close"} {
		got := work("qa", scionWorkInput{Operation: op, Number: next.Number, Path: "report.md", Content: "Accepted", Outcome: "branch_only"}).(scionIssue)
		if len(got.Assignees) != 0 {
			t.Fatalf("%s implicitly assigned work during a handoff", op)
		}
	}
	closed := work("manager", scionWorkInput{Operation: "close", Number: epic.Number}).(scionIssue)
	if closed.State != "closed" || closed.Reason != "completed" {
		t.Fatalf("completed epic stayed open: %+v", closed)
	}
}

func TestScionRoomProgressAndHandoff(t *testing.T) {
	room := apitypes.Room{ScionIssueLinks: map[int]apitypes.ScionIssueLink{1: {ThreadRootID: "topic"}}}
	commit := strings.Repeat("a", 66)
	issue := scionIssue{Number: 1, State: "open", Lane: "blocked", Progress: []scionProgress{{Commit: commit, Branch: "feature"}}}
	decorateRepositoryProgress(room, &issue)
	if !issue.Linked || issue.WorkspaceCommit != "" {
		t.Fatal("unconfirmed progress is not delivery")
	}
	if _, err := handoffRevision(issue); err == nil {
		t.Fatal("blocked handoff")
	}
	issue.Lane = "ready"
	if c, err := handoffRevision(issue); err != nil || c != "" {
		t.Fatal("initial assignment", err)
	}
	issue.Lane = "review"
	decorateRepositoryProgress(room, &issue)
	if c, err := handoffRevision(issue); err != nil || c != commit || issue.WorkspaceCommit != commit {
		t.Fatal("missing revision", err)
	}
	issue.Progress = append(issue.Progress, scionProgress{Branch: "feature", Commit: strings.Repeat("b", 66), Created: 123})
	decorateRepositoryProgress(room, &issue)
	if issue.WorkspaceCommit == commit {
		t.Fatal("stale review")
	}
}

func TestScionOpenReviewHandoffsFromMainChat(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	h.registerAppRoomTools("agent-manager")
	client := taskMCPClient(t, h, "agent-manager")
	ask := func(content string) string {
		t.Helper()
		msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: content})
		if err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	original := ask("Fix #32, test and review before merging")
	remote.issues[32] = scionIssue{Number: 32, State: "open", Lane: "ready", Paths: []string{"tool/tutorial_lib.py"}}
	remote.files = map[string]string{}
	for _, in := range []scionWorkInput{
		{Operation: "claim", Number: 32, SourceID: original},
		{Operation: "deliver", Number: 32, Path: "tool/test_tutorial.py", Content: "test", SourceID: original},
	} {
		if _, err := h.scionConversation(t.Context(), room.ID, "dev", in, false); err != nil {
			t.Fatal(err)
		}
	}
	followup := ask("How is #32 going?")
	for _, target := range []string{"qa", "dev"} {
		args := map[string]any{"room_id": room.ID, "handoff_issue": 32, "mention_id": target, "content": "Check this version"}
		if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, "", followup); err != nil {
			t.Fatal(err)
		}
		var sent, retry im.Message
		callTaskTool(t, client, "message_send", args, &sent)
		callTaskTool(t, client, "message_send", args, &retry)
		if sent.ID == "" || sent.ID != retry.ID || sent.RelatesTo == nil || sent.RelatesTo.EventID != original || !strings.Contains(sent.Content, "/commit/"+remote.review.Head) {
			t.Fatalf("wrong handoff for %s: %+v", target, sent)
		}
		if _, admitted, err := h.im.AdmitAutonomousNotification(room.ID, sent.ID, target); err != nil || !admitted {
			t.Fatalf("handoff not routed to %s: %v", target, err)
		}
	}
	if remote.issues[32].Claim != nil || remote.issues[32].State != "open" || remote.review.State != "open" {
		t.Fatal("handoffs changed the review or issue")
	}
}

func TestScionCreateFromNoticeUsesOriginalRequest(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	request, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build my blog"})
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 23; n++ {
		remote.issues[n] = scionIssue{Number: n, State: "open", Lane: "ready"}
	}
	if err := h.im.LinkScionIssue(room.ID, 18, request.ID, 0); err != nil {
		t.Fatal(err)
	}
	notice, err := h.im.DeliverEvent(im.DeliverEventRequest{RoomID: room.ID, SenderID: "dev", Content: "Review spec", Metadata: map[string]any{im.ScionIssueNoticeKey: "18"}, Event: &im.EventPayload{Key: im.ScionIssueMentionEventKey, TargetIDs: []string{h.im.ResolveUserID("manager")}}})
	if err != nil || notice.RelatesTo == nil || notice.RelatesTo.EventID != request.ID {
		t.Fatal("notice did not join task topic", err)
	}
	for _, source := range []string{notice.ID, request.ID} {
		got, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "create", Title: "Frontend", SourceID: source}, false)
		if err != nil || got.(scionIssue).Number != 24 {
			t.Fatalf("duplicate task after notice: %v %v", got, err)
		}
	}
	if topic := h.im.ScionIssueTopic(room.ID, 24); topic != request.ID {
		t.Fatalf("wrong topic %s", topic)
	}
	for _, explicit := range []bool{true, false} {
		args := map[string]any{"mention_id": "qa", "content": "Check #24"}
		if explicit {
			args["handoff_issue"] = 24
		}
		if err = h.bindAutonomousRoomMessage(args, "message_send", room.ID, "", notice.ID); err != nil {
			t.Fatal(err)
		}
		if explicit {
			if err = h.prepareScionHandoff(t.Context(), args, "manager"); err != nil {
				t.Fatal(err)
			}
		} else if _, handled, err := h.sendScionIssueReply(t.Context(), "manager", args); err != nil || handled {
			t.Fatal("cross-task message was sent to issue", err)
		}
		if args["thread_root_id"] != request.ID || len(remote.issues[18].Comments) > 0 {
			t.Fatal("frontend discussion polluted #18")
		}
	}
}
