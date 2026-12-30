package api

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"csgclaw/internal/apitypes"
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
	remote.branches["trunk"] = strings.Repeat("d", 66)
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
	if args, err := handoff("qa", 0); err != nil || platformText(args, "thread_root_id") != "" || !strings.Contains(args["content"].(string), remote.review.Head) {
		t.Fatal("QA should be able to verify the open review", args, err)
	}
	if _, err = handoff("qa", 19); err == nil {
		t.Fatal("blocked successor")
	}
	if args, err := handoff("manager", 0); err != nil || platformText(args, "thread_root_id") != "" || !strings.Contains(args["content"].(string), remote.review.Head) {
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

func TestScionOpenReviewAfterBranchOnlyTargetAdvances(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[516] = scionIssue{Number: 516, State: "open", Lane: "ready", Title: "Target advance"}
	base := remote.branches["work"]
	remote.branches["feature"] = base
	call := func(actor string, in scionWorkInput) (any, error) {
		in.Number = 516
		return h.scionConversation(t.Context(), room.ID, actor, in, false)
	}
	if _, err := call("dev", scionWorkInput{Operation: "claim", Target: "work"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call("dev", scionWorkInput{Operation: "deliver", Branch: "feature", Revision: base, Outcome: "branch_only"}); err != nil {
		t.Fatal(err)
	}
	remote.branches["work"] = strings.Repeat("f", 66)
	got, err := call("manager", scionWorkInput{Operation: "open_review"})
	if err != nil {
		t.Fatal("open_review should recover the confirmed delivery after target movement:", err)
	}
	if review := got.(scionDeliveryReview); review.Target != "work" || remote.reviews != 1 {
		t.Fatalf("recovered review did not retain its target: %+v (created %d)", review, remote.reviews)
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

func TestScionClaimKeepsExistingReviewTargetAndRequiresConfirmation(t *testing.T) {
	_, room, remote := repositoryTestRoom(t)
	issue := scionIssue{Number: 73, State: "open", Lane: "ready", Submission: &scionSubmission{Review: 9}}
	remote.review = scionDeliveryReview{Number: 9, Head: remote.branches["work"], Target: "work", State: "open"}
	if room.ScionIssueLinks == nil {
		room.ScionIssueLinks = map[int]apitypes.ScionIssueLink{}
	}
	room.ScionIssueLinks[73] = apitypes.ScionIssueLink{Review: 9}
	if _, _, _, err := resolveScionClaimTarget(t.Context(), remote, room, issue, scionWorkInput{Target: "trunk"}); err == nil || !strings.Contains(err.Error(), "existing review") {
		t.Fatalf("accepted a conflicting target without confirmation: %v", err)
	}
	target, revision, source, err := resolveScionClaimTarget(t.Context(), remote, room, issue, scionWorkInput{Target: "trunk", ConfirmTarget: true})
	if err != nil || target != "work" || revision != remote.branches["work"] || source != "existing_review" {
		t.Fatalf("did not preserve existing review target: %q %q %q %v", target, revision, source, err)
	}
}

func TestScionClaimPreservesExplicitTargetWhenRefsShareRevision(t *testing.T) {
	_, room, remote := repositoryTestRoom(t)
	remote.branches["work"] = remote.branches["trunk"]
	target, revision, source, err := resolveScionClaimTarget(t.Context(), remote, room, scionIssue{Number: 75}, scionWorkInput{Target: "work"})
	if err != nil || target != "work" || revision != remote.branches["trunk"] || source != "explicit" {
		t.Fatalf("inferred target from an identical revision: %q %q %q %v", target, revision, source, err)
	}
}

func TestScionClaimRejectsUnavailableTarget(t *testing.T) {
	_, room, remote := repositoryTestRoom(t)
	if _, _, _, err := resolveScionClaimTarget(t.Context(), remote, room, scionIssue{Number: 76}, scionWorkInput{Target: "gone"}); err == nil || !strings.Contains(err.Error(), "does not exist or cannot be read") {
		t.Fatalf("accepted an unavailable target branch: %v", err)
	}
}

func TestScionDeliveryRejectsBranchMissingTargetBase(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[74] = scionIssue{Number: 74, State: "open", Lane: "ready"}
	remote.branches["feature"] = strings.Repeat("c", 66)
	remote.mergeBase = remote.branches["trunk"]
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 74, Target: "work"}, false); err != nil {
		t.Fatal(err)
	}
	_, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "deliver", Number: 74, Branch: "feature", Revision: remote.branches["feature"]}, false)
	if err == nil || remote.reviews != 0 || len(remote.issues[74].Progress) != 0 {
		t.Fatalf("accepted delivery that omitted its target base: err=%v reviews=%d progress=%+v", err, remote.reviews, remote.issues[74].Progress)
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
	rev := remote.branches["work"]
	remote.branches["feature"] = rev
	must("dev", "claim", scionWorkInput{Target: "work"})
	delivery := must("dev", "deliver", scionWorkInput{Branch: "feature", Revision: rev})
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
	advancedReviewHead := strings.Repeat("b", 66)
	remote.branches["feature"] = advancedReviewHead
	remote.review.Head = advancedReviewHead
	remote.review.Revisions = []scionReviewRevision{{Revision: 1, Head: rev}, {Revision: 2, Head: advancedReviewHead}}
	resumed := must("dev", "resume", scionWorkInput{}).(scionIssue)
	if resumed.SourceBranch != "feature" || resumed.SourceRevision != advancedReviewHead {
		t.Fatalf("resume did not use the verified live review head: %+v", resumed)
	}
	remote.branches["other"] = advancedReviewHead
	if _, err := do("dev", "deliver", scionWorkInput{Branch: "other", Revision: advancedReviewHead}); err == nil {
		t.Fatal("accepted a different branch for the resumed review")
	}
	if remote.issues[18].Progress[len(remote.issues[18].Progress)-1].Commit != rev {
		t.Fatal("rejected branch changed the checkpoint")
	}
	remote.failSubmit = true
	if _, err := do("dev", "deliver", scionWorkInput{Path: "deliveries/blog-spec.md", Content: "Updated acceptance criteria"}); err == nil || remote.commits != 1 {
		t.Fatalf("expected one publication and failed submit: err=%v commits=%d", err, remote.commits)
	}
	remote.failSubmit = false
	revised := must("dev", "deliver", scionWorkInput{Path: "deliveries/blog-spec.md", Content: "Updated acceptance criteria"}).(scionIssue)
	if remote.reviews != 1 || remote.review.Target != "work" || remote.review.SourceBranch != "feature" || remote.review.Head != revised.WorkspaceCommit || remote.commits != 1 {
		t.Fatal("resubmission did not reuse the single review on its selected target")
	}
	if _, err := do("manager", "comment", scionWorkInput{Body: "Accepted", CommentKind: "accepted", Revision: rev}); err == nil {
		t.Fatal("accepted stale revision")
	}
	must("manager", "comment", scionWorkInput{Body: "One more change", CommentKind: "changes_requested", Revision: remote.review.Head})
	if len(remote.issues[18].Comments) != 5 {
		t.Fatal("lost verdict on new revision")
	}
	must("dev", "resume", scionWorkInput{})
	must("dev", "release", scionWorkInput{})
	reclaimed := must("dev", "claim", scionWorkInput{}).(scionIssue)
	if reclaimed.TargetBranch != "work" || remote.reviews != 1 {
		t.Fatalf("release and reclaim lost the live review target: %+v reviews=%d", reclaimed, remote.reviews)
	}
	reclaimedDelivery := must("dev", "deliver", scionWorkInput{Path: "deliveries/blog-spec.md", Content: "Final follow-up after reclaim"}).(scionIssue)
	if remote.reviews != 1 || remote.review.Head != reclaimedDelivery.WorkspaceCommit || remote.review.Target != "work" {
		t.Fatalf("reclaim created a second review instead of reusing the live one: issue=%+v review=%+v count=%d", reclaimedDelivery, remote.review, remote.reviews)
	}
}

func TestScionResumeRejectsStaleTargetBeforeClaim(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready", Title: "Blog"}
	base := remote.branches["work"]
	remote.branches["feature"] = base
	do := func(actor, op string, in scionWorkInput) (any, error) {
		in.Number, in.Operation = 18, op
		return h.scionConversation(t.Context(), room.ID, actor, in, false)
	}
	for _, step := range []struct {
		actor, op string
		input     scionWorkInput
	}{{"dev", "claim", scionWorkInput{Target: "work"}}, {"dev", "deliver", scionWorkInput{Branch: "feature", Revision: base}}, {"manager", "comment", scionWorkInput{Body: "Please revise", CommentKind: "changes_requested", Revision: base}}} {
		if _, err := do(step.actor, step.op, step.input); err != nil {
			t.Fatal(step.op, err)
		}
	}
	remote.branches["work"] = strings.Repeat("d", 66)
	remote.mergeBase = base
	claims := remote.claims
	if _, err := do("dev", "resume", scionWorkInput{}); err == nil || !strings.Contains(err.Error(), "does not include the latest target revision") {
		t.Fatalf("resumed from a source that omits the current target: %v", err)
	}
	issue := remote.issues[18]
	if issue.Claim != nil || issue.Submission == nil || remote.claims != claims {
		t.Fatalf("stale resume consumed the submission handle: issue=%+v claims=%d/%d", issue, remote.claims, claims)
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

func TestScionReviewFollowupCommit(t *testing.T) {
	for _, mode := range []string{"room merge", "already landed", "landed then native heartbeat"} {
		t.Run(mode, func(t *testing.T) {
			h, room, remote := repositoryTestRoom(t)
			remote.issues[3] = scionIssue{Number: 3, State: "open", Lane: "ready"}
			request, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build the portal"})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.im.LinkScionIssue(room.ID, 3, request.ID, 0); err != nil {
				t.Fatal(err)
			}
			var next scionIssue
			if err := json.Unmarshal([]byte(`{"number":4,"state":"open","board_lane":"ready","relations":[{"kind":"blocked_by","number":3}]}`), &next); err != nil {
				t.Fatal(err)
			}
			remote.issues[4] = next
			remote.deps[4] = []int{3}
			work := func(actor, op string, in scionWorkInput) any {
				t.Helper()
				in.Number, in.Operation = 3, op
				got, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
				if err != nil {
					t.Fatal(op, err)
				}
				return got
			}
			old, head := remote.branches["work"], strings.Repeat("c", 66)
			remote.branches["feature"] = old
			inspect := func() scionIssue {
				t.Helper()
				got, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Number: 3, Operation: "issue"}, true)
				if err != nil {
					t.Fatal(err)
				}
				return got.(scionIssue)
			}
			handoff := func(target string, next int) {
				t.Helper()
				args := map[string]any{"room_id": room.ID, "handoff_issue": 3, "mention_id": target, "content": "Verify the latest changes"}
				if next > 0 {
					args["next_issue"] = next
				}
				if err := h.prepareScionHandoff(t.Context(), args, "dev"); err != nil || !strings.Contains(args["content"].(string), "/commit/"+head) {
					t.Fatal(err, args)
				}
			}
			work("dev", "claim", scionWorkInput{Target: "work"})
			work("dev", "deliver", scionWorkInput{Branch: "feature", Revision: old})
			remote.branches["feature"], remote.mergeBase = head, old
			remote.review.Head, remote.review.SourceBranch = head, "feature"
			remote.review.Revisions = []scionReviewRevision{{Revision: 1, Head: old}, {Revision: 2, Head: head}}
			if mode == "room merge" {
				remote.failReviewRead = true
				if got := inspect(); got.Number != 3 || got.WorkspaceCommit != "" || got.ReviewError == "" {
					t.Fatal("exposed an unverified revision", got)
				}
				remote.failReviewRead = false
				if got := inspect(); got.WorkspaceCommit != head {
					t.Fatal("still reporting the first delivery", got)
				}
				work("dev", "comment", scionWorkInput{Revision: head, CommentKind: "delivery", Body: "Added .gitignore"})
				if got := work("manager", "review_status", scionWorkInput{}).(scionDeliveryReview); got.Head != head {
					t.Fatal(got)
				}
				v2 := head
				head = strings.Repeat("d", 66)
				remote.branches["feature"], remote.review.Head = head, head
				remote.review.Revisions = append(remote.review.Revisions, scionReviewRevision{Revision: 3, Head: head})
				handoff("manager", 0)
				if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "comment", Number: 3, CommentKind: "delivery", Body: "Stale", Revision: old}, false); err == nil {
					t.Fatal("recorded evidence against a stale revision")
				}
				for _, rev := range []string{"", old, v2} {
					if _, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "merge_review", Number: 3, Revision: rev}, false); err == nil || remote.review.State != "open" {
						t.Fatal("merged without checking the updated head")
					}
				}
				work("manager", "merge_review", scionWorkInput{Revision: head})
			} else {
				// A native review_land retires the submission before the room sees it.
				issue := remote.issues[3]
				issue.Lane, issue.Submission = "ready", nil
				if mode == "landed then native heartbeat" {
					issue.Progress = append(issue.Progress, scionProgress{Created: 2, Commit: head, Branch: "feature", Agent: "manager"})
				}
				remote.issues[3] = issue
				remote.branches["trunk"], remote.review.State, remote.review.Landed = head, "landed", head
				if got := inspect(); got.WorkspaceCommit != head {
					t.Fatalf("inspection missed a native landing: %+v", got)
				}
				if mode == "already landed" {
					work("manager", "review_status", scionWorkInput{})
				}
			}
			if remote.closed != 0 {
				t.Fatal("review lookup closed an issue")
			}
			for range 2 {
				work("manager", "close", scionWorkInput{ReviewNumber: 1, Revision: head})
			}
			work("manager", "comment", scionWorkInput{Revision: head, CommentKind: "accepted", Body: "Verified final version"})
			if got := inspect(); got.WorkspaceCommit != head || remote.closed != 1 || remote.reviews != 1 || remote.claims != 1 {
				t.Fatalf("unexpected recovery: %+v", got)
			}
			handoff("qa", 4)
			updated, _ := h.im.Room(room.ID)
			if inputs, err := repositoryInputVersions(t.Context(), remote, updated, next); err != nil || inputs[3] != head {
				t.Fatalf("wrong downstream input: %v %v", inputs, err)
			}
			if _, err := h.scionConversation(t.Context(), room.ID, "qa", scionWorkInput{Number: 4, Operation: "claim"}, false); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestScionReviewFollowupRejectsUnverifiedChanges(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	old, head := remote.branches["work"], strings.Repeat("c", 66)
	p := scionProgress{Created: 1, Branch: "work", Commit: old}
	issue := scionIssue{Number: 3, Lane: "ready", State: "open", Progress: []scionProgress{p}}
	if err := h.im.RecordScionReceipt(room.ID, 3, 2, scionReceipt(p)); err != nil {
		t.Fatal(err)
	}
	review := scionDeliveryReview{Number: 2, Head: head, State: "landed", Landed: head, SourceBranch: "work", Target: "trunk", Revisions: []scionReviewRevision{{Revision: 1, Head: old}, {Revision: 2, Head: head}}}
	reject := func() {
		t.Helper()
		if _, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Number: 3, Operation: "close"}, false); err == nil || remote.closed != 0 {
			t.Fatal("closed unverified review")
		}
	}
	remote.issues[3], remote.review = issue, review
	remote.mergeBase = remote.branches["trunk"]
	reject()
	remote.mergeBase = old
	remote.review.SourceRepo = "other/demo"
	reject()
	remote.review = review
	remote.review.SourceBranch = "unrelated"
	reject()
	remote.review = review
	remote.review.Revisions = nil
	reject()
	remote.review = review
	remote.review.Target = "other"
	reject()
	remote.review = review
	issue.Timeline = []scionIssueEvent{{Kind: "reopened", Created: 2}}
	remote.issues[3] = issue
	reject()
	issue.Timeline = nil
	issue.Progress = append(issue.Progress, scionProgress{Created: 3, Commit: remote.branches["trunk"], Branch: "work"})
	remote.issues[3] = issue
	reject()
}

func TestScionReclaimAfterFailedReviewSubmission(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready"}
	head := strings.Repeat("c", 66)
	remote.branches["feature"] = head
	must := func(op string, in scionWorkInput) scionIssue {
		t.Helper()
		in.Number, in.Operation = 18, op
		got, err := h.scionConversation(t.Context(), room.ID, "dev", in, false)
		if err != nil {
			t.Fatal(op, err)
		}
		return got.(scionIssue)
	}
	must("claim", scionWorkInput{Target: "work"})
	remote.failSubmit = true
	input := scionWorkInput{Operation: "deliver", Number: 18, Branch: "feature", Revision: head}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", input, false); err == nil || remote.reviews != 1 {
		t.Fatalf("expected a created review and failed submission: %v", err)
	}
	remote.failSubmit = false
	saved, _ := h.im.Room(room.ID)
	link := saved.ScionIssueLinks[18]
	if link.Review != 1 || link.TargetBranch != "work" || link.Receipt != "" {
		t.Fatalf("expected the review reference without a receipt, got %+v", link)
	}
	must("release", scionWorkInput{})
	if linkedScionCheckpoint(remote.issues[18], link).Commit != "" {
		t.Fatal("unsubmitted review counted as a completed delivery")
	}
	for range 2 {
		claim := must("claim", scionWorkInput{})
		if claim.TargetBranch != "work" || claim.SourceBranch != "feature" || claim.SourceRevision != head {
			t.Fatalf("lost pending review on claim: %+v", claim)
		}
	}
	if got := must("deliver", input); got.WorkspaceReview != 1 || remote.reviews != 1 || remote.review.Target != "work" {
		t.Fatalf("did not reuse the original review: %+v", got)
	}
}

func TestScionResumedTextRecoversLostCommitReply(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready"}
	head := strings.Repeat("c", 66)
	remote.branches["feature"] = head
	do := func(in scionWorkInput) (any, error) {
		in.Number = 18
		return h.scionConversation(t.Context(), room.ID, "dev", in, false)
	}
	for _, in := range []scionWorkInput{{Operation: "claim", Target: "work"}, {Operation: "deliver", Branch: "feature", Revision: head}, {Operation: "resume"}} {
		if _, err := do(in); err != nil {
			t.Fatal(in.Operation, err)
		}
	}
	in := scionWorkInput{Operation: "deliver", Path: "change.txt", Content: "updated"}
	remote.loseCommitReply = true
	if _, err := do(in); err == nil || remote.commits != 1 || remote.review.Head != head {
		t.Fatalf("expected a lost commit reply before the review push: %v", err)
	}
	remote.loseCommitReply = false
	tip := remote.branches["feature"]
	entry := remote.publications[tip]
	for field, invalid := range map[string]any{"parents": []string{remote.branches["work"]}, "message": "unrelated"} {
		original := entry[field]
		entry[field] = invalid
		if _, err := do(in); err == nil || !strings.Contains(err.Error(), "has moved") {
			t.Fatalf("recovered with invalid %s: %v", field, err)
		}
		entry[field] = original
	}
	remote.mismatch = true
	if _, err := do(in); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("recovered mismatched content: %v", err)
	}
	remote.mismatch = false
	got, err := do(in)
	if err != nil || got.(scionIssue).WorkspaceCommit != tip || remote.review.Head != tip || remote.commitAttempts != 1 || remote.reviews != 1 {
		t.Fatalf("failed to recover the original publication: got=%+v attempts=%d err=%v", got, remote.commitAttempts, err)
	}
}
