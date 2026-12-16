package api

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"csgclaw/internal/im"
)

func TestScionBlogDeliveryAndParallelHandoff(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.files = map[string]string{}
	request, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build a blog"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{18, 19, 20} {
		remote.issues[n] = scionIssue{Number: n, Title: "Blog", State: "open", Lane: "ready"}
		if n != 18 {
			remote.deps[n] = []int{18}
		}
		if err = h.im.LinkScionIssue(room.ID, n, request.ID, 0); err != nil {
			t.Fatal(err)
		}
	}
	work := func(who, op string, in scionWorkInput) any {
		t.Helper()
		in.Operation = op
		if in.Number == 0 {
			in.Number = 18
		}
		res, err := h.scionConversation(t.Context(), room.ID, who, in, false)
		if err != nil {
			t.Fatal(who, op, err)
		}
		return res
	}
	handoff := func(target string, next int) (map[string]any, error) {
		args := map[string]any{"room_id": room.ID, "mention_id": target, "handoff_issue": 18, "content": "Check requirements"}
		if next != 0 {
			args["next_issue"] = next
		}
		return args, h.prepareScionHandoff(t.Context(), args, "dev")
	}
	work("dev", "claim", scionWorkInput{})
	input := scionWorkInput{Number: 18, Path: "deliveries/blog-spec.md", Content: "Health check and acceptance criteria"}
	remote.failSubmit = true
	input.Operation = "deliver"
	if _, err = h.scionConversation(t.Context(), room.ID, "dev", input, false); err == nil || remote.issues[18].Claim == nil || remote.reviews != 1 {
		t.Fatalf("failure should retain the active claim and review: %v", err)
	}
	saved, _ := h.im.Room(room.ID)
	for _, m := range saved.Messages {
		if m.Metadata["scion_action"] == "delivered" {
			t.Fatal("announced incomplete delivery")
		}
	}
	remote.failSubmit = false
	remote.loseSubmitReply = true
	for range 2 {
		got := work("dev", "deliver", input).(scionIssue)
		if got.Lane != "verifying" || got.Claim != nil || got.WorkspaceCommit != remote.review.Head || got.WorkspaceReview != 1 || got.Submission == nil || got.Submission.Review != 1 {
			t.Fatalf("bad review submission: %+v", got)
		}
	}
	work("manager", "open_review", scionWorkInput{})
	if remote.commits != 1 || remote.reviews != 1 || len(remote.issues[18].Progress) != 1 {
		t.Fatal("retry duplicated delivery")
	}
	if _, err = handoff("qa", 0); err == nil {
		t.Fatal("premature notification")
	}
	if _, err = handoff("qa", 19); err == nil {
		t.Fatal("blocked successor")
	}
	if args, err := handoff("manager", 0); err != nil || args["thread_root_id"] != request.ID || !strings.Contains(args["content"].(string), remote.review.Head) {
		t.Fatal(args, err)
	}
	if _, err = h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "close", Number: 18}, false); err == nil || remote.closed != 0 {
		t.Fatal("closed before review landed")
	}
	work("manager", "merge_review", scionWorkInput{})
	if remote.issues[18].Lane != "ready" || remote.issues[18].Submission != nil {
		t.Fatal("expected submitted review to leave board after landing")
	}
	work("manager", "close", scionWorkInput{})
	work("manager", "close", scionWorkInput{})
	a, err := handoff("qa", 19)
	if err != nil {
		t.Fatal(err)
	}
	b, err := handoff("qa", 20)
	if err != nil || a["client_message_id"] == b["client_message_id"] {
		t.Fatal("different tasks were coalesced", err)
	}
	work("qa", "claim", scionWorkInput{Number: 19})
	if _, err = handoff("qa", 19); err == nil {
		t.Fatal("notified an already active task")
	}
	if _, err = handoff("qa", 20); err != nil {
		t.Fatal(err)
	}
	if remote.closed != 1 {
		t.Fatalf("closed %d times", remote.closed)
	}
}

func TestScionRecoverUnconfirmedBlogBranch(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	root, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build a blog"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.im.LinkScionIssue(room.ID, 18, root.ID, 0); err != nil {
		t.Fatal(err)
	}
	rev := remote.branches["work"]
	remote.issues[18] = scionIssue{
		Number: 18, State: "open", Lane: "ready", Paths: []string{"deliveries/blog-spec.md"},
		Progress: []scionProgress{{Branch: "work", Commit: rev, Created: 1}},
	}
	args := map[string]any{"room_id": room.ID, "mention_id": "qa", "handoff_issue": 18, "content": "Start frontend"}
	if err := h.prepareScionHandoff(t.Context(), args, "dev"); err == nil {
		t.Fatal("unconfirmed progress used for a downstream handoff")
	}
	work := func(op string) error {
		_, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Number: 18, Operation: op, Branch: "work", Revision: rev}, false)
		return err
	}
	if err := work("close"); err == nil || !strings.Contains(err.Error(), "existing branch") {
		t.Fatal("missing recovery instructions", err)
	}
	if err := work("claim"); err != nil {
		t.Fatal(err)
	}
	remote.failReviewRead = true
	if err := work("deliver"); err == nil || remote.issues[18].Submission == nil {
		t.Fatal("expected successful submission followed by failed verification")
	}
	if err := work("deliver"); err == nil {
		t.Fatal("unverified review accepted on retry")
	}
	remote.failReviewRead = false
	for range 2 {
		if err := work("deliver"); err != nil {
			t.Fatal(err)
		}
	}
	saved, _ := h.im.Room(room.ID)
	events := 0
	for _, m := range saved.Messages {
		if m.Metadata["scion_action"] == "delivered" {
			events++
		}
	}
	if events != 1 || saved.ScionIssueLinks[18].Receipt == "" || remote.reviews != 1 || remote.commits != 0 || remote.claims != 1 {
		t.Fatal("recovery must confirm the existing revision once without publishing another file")
	}
}

func TestScionRepositoryResumeAndCommentIdentity(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready", Title: "Blog"}
	do := func(actor, op string, in scionWorkInput) (any, error) {
		in.Number, in.Operation = 18, op
		return h.scionConversation(t.Context(), room.ID, actor, in, false)
	}
	must := func(actor, op string, in scionWorkInput) any {
		t.Helper()
		x, err := do(actor, op, in)
		if err != nil {
			t.Fatal(op, err)
		}
		return x
	}
	must("dev", "claim", scionWorkInput{})
	rev := remote.branches["work"]
	delivery := must("dev", "deliver", scionWorkInput{Branch: "work", Revision: rev})
	if b, _ := json.Marshal(delivery); strings.Contains(string(b), "private-submission") || strings.Contains(string(b), "fencing_token") {
		t.Fatal("private handle exposed")
	}
	var wg sync.WaitGroup
	for _, body := range []string{"Check /api/health", "Please document /api/health"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := do("manager", "comment", scionWorkInput{Body: body, CommentKind: "changes_requested", Revision: rev}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(remote.issues[18].Comments) != 1 {
		t.Fatal("published the same verdict twice")
	}
	for _, body := range []string{"What is the page size?", "Are tags case sensitive?"} {
		must("manager", "comment", scionWorkInput{Body: body})
	}
	must("qa", "comment", scionWorkInput{Body: "Also cover errors", CommentKind: "changes_requested", Revision: rev})
	if len(remote.issues[18].Comments) != 4 {
		t.Fatal("lost discussion or another reviewer's feedback")
	}
	if _, err := do("qa", "resume", scionWorkInput{}); err == nil {
		t.Fatal("another worker resumed a submission")
	}
	must("dev", "resume", scionWorkInput{})
	revised := strings.Repeat("c", 66)
	remote.branches["fix"] = revised
	must("dev", "deliver", scionWorkInput{Branch: "fix", Revision: revised})
	if _, err := do("manager", "comment", scionWorkInput{Body: "Accepted", CommentKind: "accepted", Revision: rev}); err == nil {
		t.Fatal("accepted stale revision")
	}
	must("manager", "comment", scionWorkInput{Body: "One more change", CommentKind: "changes_requested", Revision: revised})
	if len(remote.issues[18].Comments) != 5 {
		t.Fatal("lost verdict on new revision")
	}
}

func TestScionReadyNeedsExactCompletionReceipt(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready", Title: "Spec"}
	for _, op := range []string{"claim", "deliver"} {
		if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Number: 18, Operation: op, Branch: "work", Revision: remote.branches["work"], Outcome: "branch_only"}, false); err != nil {
			t.Fatal(err)
		}
	}
	issue := remote.issues[18]
	if issue.Lane != "ready" || remote.reviews != 0 || repositoryScionCheckpoint(issue).Commit != "" {
		t.Fatal("a plain ready checkpoint must not count")
	}
	saved, _ := h.im.Room(room.ID)
	link := saved.ScionIssueLinks[18]
	if linkedScionCheckpoint(issue, link).Commit == "" {
		t.Fatal("lost confirmed branch delivery")
	}
	issue.Progress[0].Created++
	if linkedScionCheckpoint(issue, link).Commit != "" {
		t.Fatal("old receipt trusted after a new claim wrote progress")
	}
	issue.Lane = "verifying"
	if repositoryScionCheckpoint(issue).Commit != "" {
		t.Fatal("verifying without submission")
	}
}
