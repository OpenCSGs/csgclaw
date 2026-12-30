package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskconfig"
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

func TestScionHandoffFromIssueCommentSendsOneEvent(t *testing.T) {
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
	// An explicit handoff from a comment produces one event, not a comment or thread reply.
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
	if sent.ID == "" || sent.ID != retry.ID || sent.RelatesTo != nil || im.ScionHandoffIssue(sent) != item.Number || !h.participantBridgeTargetForRoomMember("dev").matches(sent.SenderID) || !strings.Contains(sent.Content, "[#2](https://scion.opencsg.com/acme/demo/issues/2)") {
		t.Fatalf("bad visible handoff: %+v %+v", sent, retry)
	}
	active, _ := h.im.Room(room.ID)
	copies := 0
	for _, msg := range active.Messages {
		if msg.ID == sent.ID {
			copies++
		}
	}
	if copies != 1 || len(remote.issues[item.Number].Comments) != 1 {
		t.Fatalf("duplicated handoff: event copies %d, comments %+v", copies, remote.issues[item.Number].Comments)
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
		if sent.ID == "" || sent.ID != retry.ID || sent.RelatesTo != nil || im.ScionHandoffIssue(sent) != 32 || !strings.Contains(sent.Content, "/commit/"+remote.review.Head) {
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

func TestScionIssue32ReviewAndRework(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	if _, _, err := h.im.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-reviewer", Name: "reviewer", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Fix Node.has()", CreatorID: "admin", Type: apitypes.RoomTypeScion, ScionRepository: "acme/demo",
		MemberIDs: []string{"manager", "dev", "qa", "reviewer"}, CoordinatorID: "manager",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote.reviews = 3
	remote.issues[32] = scionIssue{Number: 32, State: "open", Lane: "ready", Paths: []string{"tool/tutorial_lib.py"}}
	remote.issues[33] = scionIssue{Number: 33, State: "open", Lane: "ready"}
	remote.deps[33] = []int{32}
	h.registerAppRoomTools("agent-manager")
	manager := taskMCPClient(t, h, "agent-manager")
	ask := func(content string) im.Message {
		t.Helper()
		msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: content})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	original := ask("Fix #32, add tests and get QA and reviewer feedback. Wait for my confirmation before merging.")
	work := func(actor, source string, in scionWorkInput) any {
		t.Helper()
		in.Number, in.SourceID = 32, source
		result, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
		if err != nil {
			t.Fatalf("%s %s: %v", actor, in.Operation, err)
		}
		return result
	}
	admit := func(id, target string, want bool) {
		t.Helper()
		message, _ := h.im.MessageBody(room.ID, id)
		expected := original.ID
		if im.IsScionHandoff(message) {
			expected = ""
		}
		got, admitted, err := h.im.AdmitAutonomousNotification(room.ID, id, target)
		if err != nil || admitted != want || admitted && got.ThreadRootID != expected {
			t.Fatalf("notification for %s: admitted=%v thread=%q err=%v", target, admitted, got.ThreadRootID, err)
		}
	}
	handoff := func(source, target, action, head string) string {
		t.Helper()
		args := map[string]any{"handoff_issue": 32, "mention_id": target, "content": action}
		if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, "", source); err != nil {
			t.Fatal(err)
		}
		var msg im.Message
		callTaskTool(t, manager, "message_send", args, &msg)
		if msg.RelatesTo != nil || im.ScionHandoffIssue(msg) != 32 || head != "" && !strings.Contains(msg.Content, "/commit/"+head) {
			t.Fatalf("wrong version or event for %s: %+v", target, msg)
		}
		admit(msg.ID, target, true)
		return msg.ID
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "tool"), 0700); err != nil {
		t.Fatal(err)
	}
	write("tool/tutorial_lib.py", "return name in (attrs.get('class') or '').split()")
	write("tool/test_tutorial.py", "assert not has({'class': None}, 'a')")
	work("manager", original.ID, scionWorkInput{Operation: "assign", OwnerID: "dev"})
	dev := handoff(original.ID, "dev", "Fix Node.has() and add tests", "")
	claim := work("dev", dev, scionWorkInput{Operation: "claim"}).(scionIssue)
	deliver := func(source, base string, files ...string) string {
		t.Helper()
		delivered := work("dev", source, scionWorkInput{Operation: "deliver", Revision: base, WorkspaceFiles: files}).(scionIssue)
		if delivered.WorkspaceReview != 4 || delivered.WorkspaceCommit != remote.review.Head || delivered.Claim != nil || delivered.State != "open" || remote.reviews != 4 {
			t.Fatalf("expected a single open review 4: %+v", delivered)
		}
		return delivered.WorkspaceCommit
	}
	first := deliver(dev, claim.TargetRevision, "tool/tutorial_lib.py", "tool/test_tutorial.py")
	remote.review.Revisions = []scionReviewRevision{{Revision: 1, Head: first}}
	if remote.files[first+"/tool/tutorial_lib.py"] == "" || remote.files[first+"/tool/test_tutorial.py"] == "" {
		t.Fatal("the initial review must contain both files")
	}
	verdict := func(actor, source, kind, head, body string, targets ...string) string {
		t.Helper()
		in := scionWorkInput{Operation: "comment", Body: body, CommentKind: kind, Revision: head, MentionIDs: targets}
		comment := work(actor, source, in).(scionComment)
		retry := work(actor, source, in).(scionComment)
		if comment.ID == 0 || comment.ID != retry.ID || comment.NoticeFailed || retry.NoticeFailed || !strings.Contains(comment.Body, head) {
			t.Fatalf("verdict was not recorded once for %s: %+v %+v", actor, comment, retry)
		}
		// The addressed event is private to the recipients, outside the public room history.
		id := fmt.Sprintf("scion-comment-32-%d-%s", comment.ID, h.im.ResolveUserID(actor))
		msg, ok := h.im.MessageBody(room.ID, id)
		if !ok || im.ScionIssueNoticeNumber(msg) != 32 || !strings.Contains(msg.Content, head) {
			t.Fatalf("missing verdict notification: %+v", msg)
		}
		for _, target := range targets {
			admit(msg.ID, target, true)
			admit(msg.ID, target, false)
		}
		return msg.ID
	}
	qa := handoff(original.ID, "qa", "Test review 4", first)
	reviewer := handoff(original.ID, "reviewer", "Review the diff of review 4", first)
	verdict("qa", qa, "accepted", first, "Missing class test passed", "manager")
	rework := verdict("reviewer", reviewer, "changes_requested", first, "Add a multiple-class case", "dev", "manager")
	admit(rework, "qa", false)
	if remote.claims != 1 || remote.issues[32].Claim != nil {
		t.Fatal("checking the review must not require a new claim")
	}
	resumed := work("dev", rework, scionWorkInput{Operation: "resume"}).(scionIssue)
	if resumed.SourceRevision != first || resumed.SourceBranch != remote.review.SourceBranch {
		t.Fatal("rework lost the original review baseline")
	}
	write("tool/test_tutorial.py", "assert not has({'class': None}, 'a')\nassert has({'class': 'a b'}, 'b')")
	second := deliver(rework, resumed.SourceRevision, "tool/test_tutorial.py")
	if second == first || len(remote.review.Revisions) != 2 || remote.review.Revisions[1].Head != second || remote.claims != 2 {
		t.Fatal("rework did not update the original review")
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "qa", scionWorkInput{Number: 32, Operation: "comment", CommentKind: "accepted", Revision: first, Body: "Old result", MentionIDs: []string{"manager"}}, false); err == nil {
		t.Fatal("accepted the previous revision")
	}
	// The new delivery, not a second human prompt, initiates the next round.
	notice := map[string]any{"handoff_issue": 32, "mention_id": "manager", "content": "Review 4 updated. Please coordinate rechecking."}
	if err := h.bindAutonomousRoomMessage(notice, "message_send", room.ID, original.ID, rework); err != nil {
		t.Fatal(err)
	}
	h.registerAppRoomTools("agent-dev")
	var sent im.Message
	callTaskTool(t, taskMCPClient(t, h, "agent-dev"), "message_send", notice, &sent)
	admit(sent.ID, "manager", true)
	for _, member := range []string{"qa", "reviewer"} {
		source := handoff(sent.ID, member, "Recheck review 4", second)
		verdict(member, source, "accepted", second, "Verified both cases", "manager")
	}
	if len(remote.issues[32].Comments) != 4 || remote.review.State != "open" || remote.closed != 0 || remote.issues[32].Claim != nil {
		t.Fatal("review must wait for user confirmation with both current results")
	}
	if err := h.prepareScionHandoff(t.Context(), map[string]any{"room_id": room.ID, "handoff_issue": 32, "next_issue": 33, "mention_id": "dev", "content": "Start #33"}, "manager"); err == nil {
		t.Fatal("dependent work started before acceptance")
	}
	report := work("manager", sent.ID, scionWorkInput{Operation: "report", Outcome: "needs_attention", Body: "QA and reviewer verified review 4 at " + second + ". Please confirm the merge."}).(im.Message)
	if report.RelatesTo != nil || len(report.Mentions) != 1 || report.Mentions[0].ID != h.im.ResolveUserID("admin") {
		t.Fatalf("missing confirmation request in main chat: %+v", report)
	}
	approval := ask("Merge the verified revision and close #32.")
	work("manager", approval.ID, scionWorkInput{Operation: "merge_review", ReviewNumber: 4, Revision: second})
	work("manager", approval.ID, scionWorkInput{Operation: "close", ReviewNumber: 4, Revision: second})
	if remote.closed != 1 || remote.review.State != "landed" || remote.issues[32].State != "closed" {
		t.Fatal("confirmed delivery did not finish")
	}
}

func TestScionVerdictRetriesNoticeOnly(t *testing.T) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	var err error
	h.im, err = im.NewServiceFromPath(filepath.Join(root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"manager", "dev", "qa"} {
		if _, _, err := h.im.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-" + id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Review", CreatorID: "admin", Type: apitypes.RoomTypeScion,
		MemberIDs: []string{"manager", "dev", "qa"}, CoordinatorID: "manager", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 66)
	remote.issues[32] = scionIssue{Number: 32, State: "open", Lane: "verifying", Submission: &scionSubmission{Review: 4},
		Progress: []scionProgress{{Created: 1, Branch: "fix", Commit: head}}}
	in := scionWorkInput{Operation: "comment", Number: 32, CommentKind: "changes_requested", Revision: head,
		Body: "Fix the missing class case", MentionIDs: []string{"dev"}}
	post := func() scionComment {
		t.Helper()
		result, err := h.scionConversation(t.Context(), room.ID, "qa", in, false)
		if err != nil {
			t.Fatal(err)
		}
		return result.(scionComment)
	}
	// Simulate a local persistence error after the remote comment was saved.
	session := filepath.Join(root, "sessions", room.ID+".jsonl")
	if err := os.Rename(session, session+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(session, 0700); err != nil {
		t.Fatal(err)
	}
	first := post()
	if !first.NoticeFailed || first.ID == 0 {
		t.Fatalf("expected a saved comment and failed notice: %+v", first)
	}
	if err := os.Remove(session); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(session+".saved", session); err != nil {
		t.Fatal(err)
	}
	retry := post()
	if retry.NoticeFailed || first.ID != retry.ID || len(remote.issues[32].Comments) != 1 {
		t.Fatalf("retry did not reuse the saved comment: %+v", retry)
	}
	id := fmt.Sprintf("scion-comment-32-%d-%s", retry.ID, h.im.ResolveUserID("qa"))
	if _, admitted, err := h.im.AdmitAutonomousNotification(room.ID, id, "dev"); err != nil || !admitted {
		t.Fatalf("retry did not reach dev: %v", err)
	}
	in.MentionIDs = []string{"manager"}
	if _, err := h.scionConversation(t.Context(), room.ID, "qa", in, false); err == nil {
		t.Fatal("retry changed the recipients of an existing verdict")
	}
}

func TestScionCreateAndHandoffWithoutExplicitSource(t *testing.T) {
	for _, mode := range []string{"issue comment", "no message", "unavailable source"} {
		t.Run(mode, func(t *testing.T) {
			h, room, remote := repositoryTestRoom(t)
			h.registerAppRoomTools("agent-manager")
			client := taskMCPClient(t, h, "agent-manager")
			remote.issues[1] = scionIssue{Number: 1, State: "open", Lane: "ready"}
			var source, root string
			if mode == "unavailable source" {
				source = "missing"
			}
			if mode == "issue comment" {
				manager, _ := h.im.User(room.CoordinatorID)
				comment := scionComment{ID: 8006, Body: "@manager Ask QA to plan the tests"}
				if err := h.sendScionCommentNotice(room, room.CreatedBy, 1, comment, []im.User{manager}); err != nil {
					t.Fatal(err)
				}
				saved, _ := h.im.Room(room.ID)
				root = saved.Messages[len(saved.Messages)-2].ID
				source = saved.Messages[len(saved.Messages)-1].ID
			}
			conversation := roomToolConversation(t, room.ID, "")
			for range 2 {
				args := map[string]any{"operation": "create", "title": "Test plan", "parent": 1}
				if err := h.scopeAppPlatformRoomConversation("agent-manager", "room_scion_work", conversation, source, args); err != nil {
					t.Fatal(err)
				}
				var in scionWorkInput
				raw, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &in); err != nil {
					t.Fatal(err)
				}
				got, err := h.scionConversation(t.Context(), room.ID, "manager", in, false)
				if err != nil || got.(scionIssue).Number != 2 {
					t.Fatalf("create: %+v %v", got, err)
				}
				handoff := map[string]any{"handoff_issue": 2, "mention_id": "qa", "content": "Plan the tests"}
				if err := h.bindAutonomousRoomMessage(handoff, "message_send", room.ID, "", source); err != nil {
					t.Fatal(err)
				}
				callTaskTool(t, client, "message_send", handoff, nil)
			}
			if root == "" {
				root = scionKey(room.ID, "event/created/", 2)
			}
			live, _ := h.im.Room(room.ID)
			var deliveries []im.Message
			for _, m := range live.Messages {
				if im.ScionHandoffIssue(m) == 2 {
					deliveries = append(deliveries, m)
				}
			}
			if len(deliveries) != 1 || deliveries[0].RelatesTo != nil || len(remote.issues) != 2 || h.im.ScionIssueTopic(room.ID, 2) != root {
				t.Fatalf("expected one linked child and one top-level handoff, got %d events", len(deliveries))
			}
			if _, admitted, err := h.im.AdmitAutonomousNotification(room.ID, deliveries[0].ID, "qa"); err != nil || !admitted {
				t.Fatalf("handoff not delivered to QA: %v", err)
			}
			if !strings.Contains(deliveries[0].Content, "[#2](https://scion.opencsg.com/acme/demo/issues/2)") {
				t.Fatal("handoff lost the child issue link")
			}
			_, err := h.scionConversation(t.Context(), room.ID, "qa", scionWorkInput{
				Operation: "comment", Number: 2, Body: "Plan ready",
			}, false)
			if err != nil || len(remote.issues[2].Comments) != 1 {
				t.Fatalf("direct comment without a source: %v", err)
			}
		})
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
			if platformText(args, "thread_root_id") != "" || len(remote.issues[18].Comments) > 0 {
				t.Fatal("explicit handoff should not touch the source issue or a topic")
			}
		} else {
			args["content"] = "Please review this specification"
			if _, handled, err := h.sendScionIssueReply(t.Context(), "manager", args); err != nil || !handled || len(remote.issues[18].Comments) != 1 {
				t.Fatal("reply to an issue mention must stay on the issue", err)
			}
		}
	}
}
