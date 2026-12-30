package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskconfig"
)

// Advance remote state at an exact operation boundary without timing a goroutine.
type reviewGuardClient struct {
	*testScion
	after                 func(string, map[string]any)
	failBefore, loseReply string
	loseCheckpoint        bool
	failCheckpointBefore  bool
	failReadback          bool
	truncated             bool
	predecessor           string
}

func (c *reviewGuardClient) Call(ctx context.Context, name string, args map[string]any, dest any) error {
	if c.failCheckpointBefore && name == "issue_claim_heartbeat" && args["commit"] != nil {
		if c.failReadback {
			c.failBefore = "issue_get"
		}
		return errors.New("checkpoint request not sent")
	}
	if name == c.failBefore {
		return errors.New("request not sent")
	}
	if name == "review_list" {
		if args["state"] != "all" || args["limit"] != 2000 {
			return errors.New("incomplete review lookup")
		}
		reviews := []scionDeliveryReview{}
		if c.review.Number > 0 {
			reviews = append(reviews, c.review)
		}
		return reviewGuardReply(dest, map[string]any{"reviews": reviews, "truncated": c.truncated})
	}
	if name == "merge_base" && c.predecessor != "" && args["a"] == c.predecessor && (args["b"] == c.review.Head || args["b"] == c.branches["feature"]) {
		return reviewGuardReply(dest, map[string]any{"bases": []string{c.predecessor}})
	}
	if name == c.loseReply {
		dest = nil
	}
	err := c.testScion.Call(ctx, name, args, dest)
	if err == nil && c.loseCheckpoint && name == "issue_claim_heartbeat" && args["commit"] != nil {
		if c.failReadback {
			c.failBefore = "issue_get"
		}
		return errors.New("checkpoint reply lost")
	}
	if err == nil && name == c.loseReply {
		return errors.New("reply lost")
	}
	if err == nil && c.after != nil {
		c.after(name, args)
	}
	return err
}

func reviewGuardReply(dest, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
}

type reviewGuardFixture struct {
	*reviewGuardClient
	t         *testing.T
	h         *Handler
	room      apitypes.Room
	published scionWorkInput
}

func newReviewGuardFixture(t *testing.T) *reviewGuardFixture {
	t.Helper()
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Review guards", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "change.txt"), []byte("follow-up"), 0600); err != nil {
		t.Fatal(err)
	}
	c := &reviewGuardClient{testScion: remote}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return c, nil }
	c.issues[516] = scionIssue{Number: 516, State: "open", Lane: "ready"}
	c.branches["feature"] = strings.Repeat("c", 66)
	f := &reviewGuardFixture{c, t, h, room, scionWorkInput{Branch: "feature", Revision: c.branches["feature"]}}
	f.must("claim", scionWorkInput{Target: "work"})
	return f
}

func (f *reviewGuardFixture) do(op string, in scionWorkInput) (any, error) {
	in.Operation, in.Number = op, 516
	return f.h.scionConversation(f.t.Context(), f.room.ID, "dev", in, false)
}

func (f *reviewGuardFixture) must(op string, in scionWorkInput) scionIssue {
	f.t.Helper()
	result, err := f.do(op, in)
	if err != nil {
		f.t.Fatal(op, err)
	}
	return result.(scionIssue)
}

func TestScionReviewGuardTargetAdvances(t *testing.T) {
	for _, step := range []string{"commit", "checkpoint", "review_push"} {
		t.Run(step, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			f.must("deliver", f.published)
			f.must("resume", scionWorkInput{})
			f.after = func(name string, args map[string]any) {
				if name == step || step == "checkpoint" && name == "issue_claim_heartbeat" && args["commit"] != nil {
					f.mergeBase = f.branches["work"]
					f.branches["work"] = strings.Repeat("d", 66)
				}
			}
			input := scionWorkInput{Path: "change.txt", Content: "follow-up"}
			for range 2 {
				_, err := f.do("deliver", input)
				if err == nil || !strings.Contains(err.Error(), "advanced") || f.issues[516].Submission != nil {
					t.Fatalf("submitted after target advanced at %s: %v", step, err)
				}
				if step != "review_push" && f.review.Head != f.published.Revision {
					t.Fatal("pushed stale work to the review")
				}
				if step == "commit" && len(f.issues[516].Progress) != 1 {
					t.Fatal("checkpointed stale work")
				}
				if f.commits != 1 {
					t.Fatalf("unexpected commit count %d", f.commits)
				}
			}
		})
	}
}

func TestScionMergeReviewRejectsStaleTargetBase(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.must("deliver", f.published)
	f.mergeBase, f.branches["work"] = f.branches["work"], strings.Repeat("d", 66)
	if _, err := f.h.scionConversation(t.Context(), f.room.ID, "manager", scionWorkInput{Operation: "merge_review", Number: 516}, false); err == nil || f.review.State != "open" {
		t.Fatalf("merged a review without the latest target base: %v, %+v", err, f.review)
	}
}

func TestScionReviewGuardBeforePublication(t *testing.T) {
	for _, change := range []string{"closed", "retargeted", "other repository", "other branch", "other head"} {
		t.Run(change, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			f.must("deliver", f.published)
			f.must("resume", scionWorkInput{})
			original := f.review
			switch change {
			case "closed":
				f.review.State = "closed"
			case "retargeted":
				f.review.Target = "trunk"
			case "other repository":
				f.review.SourceRepo = "other/demo"
			case "other branch":
				f.review.SourceBranch = "other"
			case "other head":
				f.review.Head = strings.Repeat("d", 66)
			}
			for _, in := range []scionWorkInput{
				{Path: "change.txt", Content: "follow-up"},
				{WorkspaceFiles: []string{"change.txt"}, Revision: f.published.Revision},
				f.published,
			} {
				if _, err := f.do("deliver", in); err == nil || f.commitAttempts != 0 || len(f.issues[516].Progress) != 1 {
					t.Fatalf("delivery changed state before rejecting %s: attempts=%d err=%v", change, f.commitAttempts, err)
				}
			}
			f.review = original
			f.branches["feature"] = strings.Repeat("e", 66)
			f.must("deliver", scionWorkInput{Branch: "feature", Revision: f.branches["feature"]})
		})
	}
}

func TestScionReviewGuardClaimSourceRepo(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.must("deliver", f.published)
	f.review.SourceRepo = "other/demo"
	if _, err := f.do("resume", scionWorkInput{}); err == nil || f.issues[516].Submission == nil || f.claims != 1 {
		t.Fatalf("resumed a cross-repository review: %v", err)
	}
	f.review.SourceRepo = "user/acme/demo"
	f.must("resume", scionWorkInput{})
	f.must("release", scionWorkInput{})
	f.review.SourceRepo = "other/demo"
	if _, err := f.do("claim", scionWorkInput{}); err == nil || f.claims != 2 {
		t.Fatalf("reclaimed a cross-repository review: %v", err)
	}
}

func TestScionReviewGuardSelfDelivery(t *testing.T) {
	for _, outcome := range []string{"", "branch_only"} {
		t.Run("outcome="+outcome, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			_, err := f.do("deliver", scionWorkInput{Branch: "work", Revision: f.branches["work"], Outcome: outcome})
			if err == nil || len(f.issues[516].Progress) != 0 || f.issues[516].Claim == nil {
				t.Fatalf("delivery from the target changed the claim: %v", err)
			}
			f.must("deliver", f.published)
		})
	}
}

func TestScionReviewGuardDeletedTarget(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.must("deliver", f.published)
	f.must("resume", scionWorkInput{})
	f.must("release", scionWorkInput{})
	delete(f.branches, "work")
	in := scionWorkInput{Target: "trunk"}
	if _, err := f.do("claim", in); err == nil {
		t.Fatal("ignored missing target of a live review")
	}
	f.review.State = "closed"
	claim := f.must("claim", in)
	if claim.TargetBranch != "trunk" || claim.TargetRevision != f.branches["trunk"] || claim.SourceBranch != "" {
		t.Fatalf("wrong target after closed review: %+v", claim)
	}
	// The same commit on a different target must not replay the old review_create.
	f.must("deliver", f.published)
	if f.reviews != 2 || f.review.Target != "trunk" {
		t.Fatal("did not open a new review against the selected target")
	}
}

func TestScionReviewGuardRetrySubmissionAfterTargetAdvance(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.must("deliver", f.published)
	f.must("resume", scionWorkInput{})
	input := scionWorkInput{WorkspaceFiles: []string{"change.txt"}, Revision: f.published.Revision}
	f.failSubmit = true
	if _, err := f.do("deliver", input); err == nil || f.review.Head == f.published.Revision {
		t.Fatalf("expected updated review with failed submission: %v", err)
	}
	head := f.review.Head
	f.failSubmit = false
	f.mergeBase = f.branches["work"]
	f.branches["work"] = strings.Repeat("d", 66)
	got := f.must("deliver", input)
	if got.WorkspaceCommit != head || got.WorkspaceReview != 1 || f.commits != 1 || f.reviews != 1 || len(f.issues[516].Progress) != 2 {
		t.Fatalf("retry failed to reuse the verified publication: %+v", got)
	}
}

func TestScionReviewGuardHeartbeat(t *testing.T) {
	for _, mode := range []string{"text", "branch_only"} {
		for _, change := range []string{"work", "delete work", "feature", "trunk"} {
			t.Run(mode+"/"+change, func(t *testing.T) {
				f := newReviewGuardFixture(t)
				input := f.published
				input.Outcome = "branch_only"
				if mode == "text" {
					f.must("deliver", f.published)
					f.must("resume", scionWorkInput{})
					input = scionWorkInput{Path: "change.txt", Content: "follow-up"}
				}
				f.after = func(name string, args map[string]any) {
					if name != "issue_claim_heartbeat" || (args["commit"] != nil) != (mode == "branch_only") {
						return
					}
					f.after = nil
					if change == "delete work" {
						delete(f.branches, "work")
					} else {
						f.branches[change] = strings.Repeat("d", 66)
					}
				}
				_, err := f.do("deliver", input)
				room, _ := f.h.im.Room(f.room.ID)
				link := room.ScionIssueLinks[516]
				if change == "trunk" {
					if err != nil || link.Receipt == "" {
						t.Fatalf("unrelated default branch blocked delivery: %v", err)
					}
					return
				}
				if err == nil || f.commitAttempts != 0 || f.issues[516].Claim == nil || link.Receipt != "" {
					t.Fatalf("stale delivery: attempts=%d link=%+v err=%v", f.commitAttempts, link, err)
				}
			})
		}
	}
}

func TestScionReviewGuardReclaimPendingMutation(t *testing.T) {
	for _, mode := range []string{"lost create", "failed push", "lost push", "workspace push"} {
		t.Run(mode, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			input := f.published
			if mode == "lost create" {
				f.loseReply = "review_create"
			} else {
				f.must("deliver", input)
				f.must("resume", scionWorkInput{})
				input = scionWorkInput{Path: "change.txt", Content: "follow-up"}
				if mode == "workspace push" {
					input = scionWorkInput{WorkspaceFiles: []string{"change.txt"}, Revision: f.published.Revision}
				}
				if mode == "lost push" {
					f.loseReply = "review_push"
				} else {
					f.failBefore = "review_push"
				}
			}
			if _, err := f.do("deliver", input); err == nil || f.reviews != 1 {
				t.Fatalf("expected pending mutation: %v", err)
			}
			f.loseReply, f.failBefore = "", ""
			head, key := f.branches["feature"], f.reviewKey
			retry := scionWorkInput{Branch: "feature", Revision: head}
			branchOnly := retry
			branchOnly.Outcome = "branch_only"
			if _, err := f.do("deliver", branchOnly); err == nil {
				t.Fatal("bypassed pending review with branch_only")
			}
			f.must("release", scionWorkInput{})
			saved, _ := f.h.im.Room(f.room.ID)
			if saved.ScionIssueLinks[516].Receipt != "" {
				t.Fatal("pending review recorded as completed")
			}
			reject := func(in scionWorkInput) {
				t.Helper()
				if _, err := f.do("claim", in); err == nil || f.issues[516].Claim != nil {
					t.Fatal("claimed despite conflicting review or checkpoint")
				}
			}
			reject(scionWorkInput{Target: "trunk"})
			f.branches["feature"] = strings.Repeat("e", 66)
			reject(scionWorkInput{})
			f.branches["feature"] = head
			progress := f.issues[516].Progress
			progress[len(progress)-1].Commit = strings.Repeat("e", 66)
			reject(scionWorkInput{})
			progress[len(progress)-1].Commit = head
			if mode != "lost create" {
				previous := f.review.Head
				f.review.Head = strings.Repeat("f", 66)
				reject(scionWorkInput{})
				f.review.Head = previous
			}
			for range 2 {
				claim := f.must("claim", scionWorkInput{})
				if claim.TargetBranch != "work" || claim.SourceBranch != "feature" || claim.SourceRevision != head {
					t.Fatalf("wrong retry identity: %+v", claim)
				}
			}
			if _, err := f.do("deliver", branchOnly); err == nil {
				t.Fatal("dropped pending review on reclaim")
			}
			if _, err := f.do("deliver", scionWorkInput{Branch: "trunk", Revision: f.branches["trunk"]}); err == nil {
				t.Fatal("replaced pending source on reclaim")
			}
			if _, err := f.do("deliver", scionWorkInput{Path: "change.txt", Content: "unrelated"}); err == nil {
				t.Fatal("replaced pending content on reclaim")
			}
			if mode == "lost push" || mode == "workspace push" {
				retry = input
			}
			got := f.must("deliver", retry)
			if got.WorkspaceCommit != head || got.WorkspaceReview != 1 || f.review.Head != head || f.review.Target != "work" || f.reviews != 1 || f.reviewKey != key || f.commits > 1 {
				t.Fatalf("did not finish the original review: %+v", got)
			}
			f.must("resume", scionWorkInput{})
			f.must("deliver", scionWorkInput{Path: "change.txt", Content: "another change"})
		})
	}
}

func TestScionReviewGuardExpiredCreate(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.loseReply = "review_create"
	if _, err := f.do("deliver", f.published); err == nil {
		t.Fatal("expected lost response")
	}
	f.loseReply = ""
	f.must("release", scionWorkInput{})
	saved, _ := f.h.im.Room(f.room.ID)
	pending := saved.ScionIssueLinks[516].PendingReview
	pending.CreatedAt = 1
	if err := f.h.im.RecordScionPendingReview(f.room.ID, 516, 0, "work", pending); err != nil {
		t.Fatal(err)
	}
	f.reviewKey = "" // Scion no longer remembers the idempotency key.
	f.must("claim", scionWorkInput{})
	if _, err := f.do("deliver", f.published); err == nil || !strings.Contains(err.Error(), "review_number") || f.reviews != 1 {
		t.Fatalf("replayed expired create: %v", err)
	}
	retry := f.published
	retry.ReviewNumber = 1
	f.review.Target = "trunk"
	if _, err := f.do("deliver", retry); err == nil || f.issues[516].Submission != nil {
		t.Fatal("accepted a different target")
	}
	f.review.Target = "work"
	if got := f.must("deliver", retry); got.WorkspaceReview != 1 || f.reviews != 1 {
		t.Fatal("did not recover existing review")
	}
}

func TestScionReclaimedWorkspaceUsesFreshSourceRevision(t *testing.T) {
	for _, mode := range []string{"create", "push"} {
		t.Run(mode, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			base := f.branches["work"]
			if mode == "push" {
				f.must("deliver", f.published)
				base = f.must("resume", scionWorkInput{}).SourceRevision
				f.failBefore = "review_push"
			} else {
				f.loseReply = "review_create"
			}
			files := scionWorkInput{WorkspaceFiles: []string{"change.txt"}, Revision: base}
			if _, err := f.do("deliver", files); err == nil || f.commits != 1 {
				t.Fatalf("expected interrupted publication: %v", err)
			}
			f.loseReply, f.failBefore = "", ""
			f.must("release", scionWorkInput{})
			claimed := f.must("claim", scionWorkInput{})
			files.Revision = claimed.SourceRevision
			entry := f.publications[files.Revision]
			parents := entry["parents"]
			entry["parents"] = []string{strings.Repeat("f", 66)}
			if _, err := f.do("deliver", files); err == nil {
				t.Fatal("accepted a different workspace parent")
			}
			entry["parents"] = parents
			got := f.must("deliver", files)
			if got.WorkspaceCommit != files.Revision || got.WorkspaceReview != 1 || f.commits != 1 || f.reviews != 1 {
				t.Fatalf("did not reuse the checkpoint: %+v", got)
			}
		})
	}
}

func TestScionReclaimAfterCheckpointReadFailure(t *testing.T) {
	for _, read := range []string{"review_get", "ref_list"} {
		t.Run(read, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			f.must("deliver", f.published)
			f.must("resume", scionWorkInput{})
			f.after = func(name string, args map[string]any) {
				if name == "issue_claim_heartbeat" && args["commit"] != nil {
					f.failBefore = read
					f.after = nil
				}
			}
			if _, err := f.do("deliver", scionWorkInput{Path: "change.txt", Content: "follow-up"}); err == nil || f.review.Head != f.published.Revision {
				t.Fatalf("expected failed read before push: %v", err)
			}
			f.failBefore = ""
			f.must("release", scionWorkInput{})
			claim := f.must("claim", scionWorkInput{})
			got := f.must("deliver", scionWorkInput{Branch: claim.SourceBranch, Revision: claim.SourceRevision})
			if got.WorkspaceReview != 1 || got.WorkspaceCommit != f.branches["feature"] || f.review.Head != got.WorkspaceCommit || f.commits != 1 {
				t.Fatalf("did not finish pending push: %+v", got)
			}
		})
	}
}

func TestScionReconcilePendingReview(t *testing.T) {
	for _, mode := range []string{"lost create", "lost push", "failed push"} {
		t.Run(mode, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			input := f.published
			if mode == "lost create" {
				f.loseReply = "review_create"
			} else {
				f.must("deliver", input)
				f.must("resume", scionWorkInput{})
				input = scionWorkInput{Path: "change.txt", Content: "follow-up"}
				if mode == "lost push" {
					f.loseReply = "review_push"
				} else {
					f.failBefore = "review_push"
				}
			}
			if _, err := f.do("deliver", input); err == nil {
				t.Fatal("expected interrupted review")
			}
			f.loseReply, f.failBefore = "", ""
			f.must("release", scionWorkInput{})
			pending, old := f.branches["feature"], f.review.Head
			f.mergeBase, f.branches["work"] = f.branches["work"], strings.Repeat("d", 66)
			reclaim := scionWorkInput{ReviewNumber: 1}
			reject := func() {
				t.Helper()
				if _, err := f.do("claim", reclaim); err == nil || f.issues[516].Claim != nil {
					t.Fatal("accepted unverified reconciliation")
				}
			}
			reject()
			next := strings.Repeat("e", 66)
			f.branches["feature"] = next
			reject() // no matching live review
			f.review.Head = next
			f.mergeBase = ""
			reject() // no review history
			f.review.Revisions = []scionReviewRevision{{Revision: 1, Head: old}, {Revision: 2, Head: next}}
			reject() // does not descend from checkpoint
			f.predecessor = pending
			f.mergeBase = f.published.Revision
			reject() // lacks current target
			f.mergeBase = ""
			f.review.SourceBranch = "unrelated"
			reject()
			f.review.SourceBranch = "feature"
			f.review.SourceRepo = "other/demo"
			reject()
			f.review.SourceRepo = ""
			reclaim.ReviewNumber = 0
			reject() // never opt into reconciliation implicitly
			reclaim.ReviewNumber = 1
			claim := f.must("claim", reclaim)
			if claim.SourceRevision != next || claim.TargetRevision != f.branches["work"] {
				t.Fatalf("stale pin: %+v", claim)
			}
			if _, err := f.do("deliver", scionWorkInput{Branch: "feature", Revision: pending}); err == nil {
				t.Fatal("accepted stale delivery")
			}
			got := f.must("deliver", scionWorkInput{Branch: "feature", Revision: next})
			if got.WorkspaceCommit != next || got.WorkspaceReview != 1 || f.reviews != 1 {
				t.Fatalf("lost reconciled review: %+v", got)
			}
		})
	}
}

func newExpiredCreateFixture(t *testing.T) *reviewGuardFixture {
	t.Helper()
	f := newReviewGuardFixture(t)
	f.failBefore = "review_create"
	if _, err := f.do("deliver", f.published); err == nil || f.reviews != 0 {
		t.Fatal("expected unsent create")
	}
	f.failBefore = ""
	f.must("release", scionWorkInput{})
	room, _ := f.h.im.Room(f.room.ID)
	pending := room.ScionIssueLinks[516].PendingReview
	pending.CreatedAt = 1
	if err := f.h.im.RecordScionPendingReview(f.room.ID, 516, 0, "work", pending); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestScionExpiredCreateWithoutReview(t *testing.T) {
	f := newExpiredCreateFixture(t)
	f.must("claim", scionWorkInput{})
	retry := f.published
	reject := func() {
		t.Helper()
		if _, err := f.do("deliver", retry); err == nil || f.reviews != 0 || f.issues[516].Claim == nil {
			t.Fatal("blindly retried expired create")
		}
	}
	reject()
	retry.ConfirmNoReview = true
	f.failBefore = "review_list"
	reject()
	f.failBefore = ""
	f.truncated = true
	reject()
	f.truncated = false
	f.review = scionDeliveryReview{Number: 7, State: "open", Target: "work", SourceBranch: "feature", Head: strings.Repeat("d", 66)}
	reject()
	f.review = scionDeliveryReview{Number: 8, State: "closed", Target: "trunk", SourceBranch: "other", Head: f.published.Revision}
	reject()
	f.review = scionDeliveryReview{}
	got := f.must("deliver", retry)
	if got.WorkspaceReview != 1 || f.reviews != 1 || f.review.Target != "work" {
		t.Fatalf("failed to recover: %+v", got)
	}
}

func TestScionActiveWorkspaceRetryWithPublishedTip(t *testing.T) {
	for _, step := range []string{"review_create", "review_push", "issue_claim_submit"} {
		t.Run(step, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			files := scionWorkInput{WorkspaceFiles: []string{"change.txt"}, Revision: f.branches["work"]}
			if step == "review_push" {
				f.must("deliver", f.published)
				files.Revision = f.must("resume", scionWorkInput{}).SourceRevision
			}
			if step == "review_create" {
				f.loseReply = step
			} else {
				f.failBefore = step
			}
			if _, err := f.do("deliver", files); err == nil || f.commits != 1 {
				t.Fatalf("expected interrupted delivery: %v", err)
			}
			f.loseReply, f.failBefore = "", ""
			claim := f.must("claim", scionWorkInput{})
			files.Revision = claim.SourceRevision
			if files.Revision == "" || files.Revision != f.branches[claim.SourceBranch] {
				t.Fatal("missing published tip")
			}
			path := filepath.Join(roomWorkspaceDir(f.room), "change.txt")
			if err := os.WriteFile(path, []byte("different"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := f.do("deliver", files); err == nil {
				t.Fatal("accepted a different digest")
			}
			if err := os.WriteFile(path, []byte("follow-up"), 0600); err != nil {
				t.Fatal(err)
			}
			got := f.must("deliver", files)
			if got.WorkspaceCommit != files.Revision || got.WorkspaceReview != 1 || f.commits != 1 || f.reviews != 1 {
				t.Fatalf("duplicated delivery: %+v", got)
			}
		})
	}
}

func TestScionLostCheckpointReply(t *testing.T) {
	for _, mode := range []string{"text", "workspace", "branch", "readback unavailable"} {
		t.Run(mode, func(t *testing.T) {
			f := newReviewGuardFixture(t)
			f.must("deliver", f.published)
			f.must("resume", scionWorkInput{})
			input := scionWorkInput{Path: "change.txt", Content: "follow-up"}
			switch mode {
			case "workspace":
				input = scionWorkInput{WorkspaceFiles: []string{"change.txt"}, Revision: f.published.Revision}
			case "branch":
				f.branches["feature"] = strings.Repeat("d", 66)
				input = scionWorkInput{Branch: "feature", Revision: f.branches["feature"]}
			}
			f.failReadback = mode == "readback unavailable"
			f.loseCheckpoint = true
			if _, err := f.do("deliver", input); err == nil || f.review.Head != f.published.Revision {
				t.Fatalf("expected uncertain checkpoint before push: %v", err)
			}
			f.loseCheckpoint, f.failBefore = false, ""
			f.must("release", scionWorkInput{})
			tip := f.branches["feature"]
			reclaim := scionWorkInput{ReviewNumber: 1}
			reject := func() {
				t.Helper()
				if _, err := f.do("claim", reclaim); err == nil || f.issues[516].Claim != nil {
					t.Fatal("accepted mismatched checkpoint, review or branch")
				}
			}
			f.branches["feature"] = strings.Repeat("e", 66)
			reject()
			f.branches["feature"] = tip
			progress := f.issues[516].Progress
			progress[len(progress)-1].Commit = f.published.Revision
			reject()
			progress[len(progress)-1].Commit = tip
			f.review.Head = strings.Repeat("f", 66)
			reject()
			f.review.Head = f.published.Revision
			claim := f.must("claim", reclaim)
			got := f.must("deliver", scionWorkInput{Branch: claim.SourceBranch, Revision: claim.SourceRevision})
			if got.WorkspaceCommit != tip || got.WorkspaceReview != 1 || f.reviews != 1 || f.commits > 1 || f.review.Head != tip {
				t.Fatalf("unexpected recovery: %+v", got)
			}
		})
	}
}

func TestScionExpiredCreateReclaimSuccessor(t *testing.T) {
	f := newExpiredCreateFixture(t)
	original := f.published.Revision
	f.mergeBase, f.branches["work"] = f.branches["work"], strings.Repeat("d", 66)
	input := scionWorkInput{ConfirmNoReview: true}
	reject := func() {
		t.Helper()
		if _, err := f.do("claim", input); err == nil || f.issues[516].Claim != nil {
			t.Fatal("reclaimed an unverified successor")
		}
	}
	reject() // stale checkpoint
	next := strings.Repeat("e", 66)
	f.branches["feature"] = next
	f.mergeBase = ""
	reject() // missing original checkpoint ancestry
	f.predecessor = original
	f.mergeBase = original
	reject() // missing target ancestry
	f.mergeBase = ""
	input.ConfirmNoReview = false
	reject()
	input.ConfirmNoReview = true
	f.truncated = true
	reject()
	f.truncated = false
	f.review = scionDeliveryReview{Number: 9, State: "open", Head: original, SourceBranch: "feature", Target: "work"}
	reject()
	f.review = scionDeliveryReview{}
	claim := f.must("claim", input)
	if claim.SourceBranch != "feature" || claim.SourceRevision != next || claim.TargetBranch != "work" || claim.TargetRevision != f.branches["work"] {
		t.Fatalf("wrong reconciled claim: %+v", claim)
	}
	if _, err := f.do("deliver", f.published); err == nil {
		t.Fatal("accepted stale delivery")
	}
	f.branches["feature"] = strings.Repeat("f", 66)
	if _, err := f.do("deliver", scionWorkInput{Branch: "feature", Revision: f.branches["feature"]}); err == nil {
		t.Fatal("accepted an unverified successor")
	}
	f.branches["feature"] = next
	retry := scionWorkInput{Branch: "feature", Revision: next}
	f.review = scionDeliveryReview{Number: 10, State: "open", Head: next, SourceBranch: "feature", Target: "work"}
	if _, err := f.do("deliver", retry); err == nil || f.reviews != 0 {
		t.Fatal("created a duplicate after reclaim")
	}
	f.review = scionDeliveryReview{}
	got := f.must("deliver", retry)
	if got.WorkspaceCommit != next || got.WorkspaceReview != 1 || f.reviews != 1 || f.review.Target != "work" {
		t.Fatalf("unexpected new review: %+v", got)
	}
}

func TestScionUnreviewedSuccessorLostCheckpoint(t *testing.T) {
	f := newExpiredCreateFixture(t)
	original := f.published.Revision
	f.mergeBase, f.branches["work"] = f.branches["work"], strings.Repeat("d", 66)
	next := strings.Repeat("e", 66)
	f.branches["feature"], f.predecessor, f.mergeBase = next, original, ""
	f.must("claim", scionWorkInput{ConfirmNoReview: true})
	f.loseCheckpoint, f.failReadback = true, true
	input := scionWorkInput{Branch: "feature", Revision: next}
	if _, err := f.do("deliver", input); err == nil {
		t.Fatal("expected lost checkpoint response")
	}
	f.loseCheckpoint, f.failReadback, f.failBefore = false, false, ""
	f.must("release", scionWorkInput{})
	claim := f.must("claim", scionWorkInput{ConfirmNoReview: true})
	if claim.SourceRevision != next {
		t.Fatalf("wrong successor: %+v", claim)
	}
	got := f.must("deliver", input)
	if got.WorkspaceCommit != next || f.reviews != 1 {
		t.Fatalf("failed recovery: %+v", got)
	}
}

func TestScionUncertainCheckpointBothOutcomes(t *testing.T) {
	for _, kind := range []string{"push", "create"} {
		for _, persisted := range []bool{false, true} {
			for _, reclaim := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/persisted=%t/reclaim=%t", kind, persisted, reclaim), func(t *testing.T) {
					var f *reviewGuardFixture
					if kind == "create" {
						f = newExpiredCreateFixture(t)
						f.branches["work"] = strings.Repeat("d", 66)
					} else {
						f = newReviewGuardFixture(t)
						f.must("deliver", f.published)
						f.must("resume", scionWorkInput{})
					}
					next := strings.Repeat("e", 66)
					f.branches["feature"], f.predecessor = next, f.published.Revision
					if kind == "create" {
						f.must("claim", scionWorkInput{ConfirmNoReview: true})
					}
					f.loseCheckpoint, f.failCheckpointBefore, f.failReadback = persisted, !persisted, true
					input := scionWorkInput{Branch: "feature", Revision: next}
					if _, err := f.do("deliver", input); err == nil {
						t.Fatal("expected an uncertain checkpoint")
					}
					f.loseCheckpoint, f.failCheckpointBefore, f.failReadback, f.failBefore = false, false, false, ""
					if reclaim {
						f.must("release", scionWorkInput{})
						claim := scionWorkInput{ReviewNumber: 1}
						if kind == "create" {
							claim = scionWorkInput{ConfirmNoReview: true}
						}
						f.must("claim", claim)
					}
					got := f.must("deliver", input)
					if got.WorkspaceCommit != next || got.WorkspaceReview != 1 || f.reviews != 1 || f.review.Head != next {
						t.Fatalf("failed to recover exact candidate: %+v", got)
					}
				})
			}
		}
	}
}

func TestScionUncertainCheckpointRejectsUnrelatedProgress(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.must("deliver", f.published)
	f.must("resume", scionWorkInput{})
	next := strings.Repeat("e", 66)
	f.branches["feature"] = next
	f.failCheckpointBefore, f.failReadback = true, true
	if _, err := f.do("deliver", scionWorkInput{Branch: "feature", Revision: next}); err == nil {
		t.Fatal("expected an uncertain checkpoint")
	}
	f.failCheckpointBefore, f.failReadback, f.failBefore = false, false, ""
	f.must("release", scionWorkInput{})
	issue := f.issues[516]
	issue.Progress = append(issue.Progress, scionProgress{Branch: "feature", Commit: next, Stage: "review", Agent: "another-agent", Created: 99})
	f.issues[516] = issue
	if _, err := f.do("claim", scionWorkInput{ReviewNumber: 1}); err == nil || f.issues[516].Claim != nil {
		t.Fatal("accepted a checkpoint from another agent")
	}
}

func TestScionTextCheckpointRetainsStageOnBranchRetry(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		t.Run(fmt.Sprintf("persisted=%t", persisted), func(t *testing.T) {
			f := newReviewGuardFixture(t)
			f.must("deliver", f.published)
			f.must("resume", scionWorkInput{})
			f.loseCheckpoint, f.failCheckpointBefore, f.failReadback = persisted, !persisted, true
			if _, err := f.do("deliver", scionWorkInput{Path: "change.txt", Content: "follow-up"}); err == nil {
				t.Fatal("expected an uncertain text checkpoint")
			}
			f.loseCheckpoint, f.failCheckpointBefore, f.failReadback, f.failBefore = false, false, false, ""
			f.must("release", scionWorkInput{})
			claim := f.must("claim", scionWorkInput{ReviewNumber: 1})
			input := scionWorkInput{Branch: claim.SourceBranch, Revision: claim.SourceRevision}
			f.failBefore = "review_push"
			for range 2 {
				if _, err := f.do("deliver", input); err == nil {
					t.Fatal("expected review push failure")
				}
				progress := f.issues[516].Progress
				if len(progress) != 2 || progress[1].Stage != "impl" {
					t.Fatalf("text checkpoint was replaced: %+v", progress)
				}
				f.must("release", scionWorkInput{})
				claim = f.must("claim", scionWorkInput{ReviewNumber: 1})
				input = scionWorkInput{Branch: claim.SourceBranch, Revision: claim.SourceRevision}
			}
			f.failBefore = ""
			got := f.must("deliver", input)
			if got.WorkspaceReview != 1 || f.commits != 1 || len(f.issues[516].Progress) != 2 {
				t.Fatalf("unexpected recovery: %+v", got)
			}
		})
	}
}

func TestScionBranchOnlyReviewAcceptsVerifiedSuccessor(t *testing.T) {
	f := newReviewGuardFixture(t)
	input := f.published
	input.Outcome = "branch_only"
	f.must("deliver", input)
	call := func(op, revision string) (any, error) {
		return f.h.scionConversation(t.Context(), f.room.ID, "manager", scionWorkInput{Operation: op, Number: 516, Revision: revision}, false)
	}
	if _, err := call("open_review", ""); err != nil {
		t.Fatal(err)
	}
	original := f.published.Revision
	f.review.Revisions = []scionReviewRevision{{Revision: 1, Head: original}}
	f.branches["work"] = strings.Repeat("d", 66)
	f.mergeBase = original
	if _, err := call("merge_review", ""); err == nil {
		t.Fatal("merged a stale target baseline")
	}
	f.mergeBase = f.branches["work"]
	next := strings.Repeat("e", 66)
	f.branches["feature"] = next
	if err := f.Call(t.Context(), "review_push", map[string]any{"number": 1, "expected_head": original, "head": next}, nil); err != nil {
		t.Fatal(err)
	}
	if result, err := call("review_status", ""); err != nil || !result.(scionDeliveryReview).RequiresVerification {
		t.Fatal("did not expose an unverified successor for rechecking", err)
	}
	if _, err := call("merge_review", next); err == nil {
		t.Fatal("merged an unverified successor")
	}
	f.predecessor = original
	f.branches["feature"] = strings.Repeat("f", 66)
	if _, err := call("review_status", ""); err == nil {
		t.Fatal("accepted a moved source branch")
	}
	f.branches["feature"] = next
	if _, err := call("review_status", ""); err != nil {
		t.Fatal("could not inspect verified successor:", err)
	}
	if _, err := call("merge_review", ""); err == nil {
		t.Fatal("merged without explicit successor revision")
	}
	if _, err := call("merge_review", original); err == nil {
		t.Fatal("merged with the old revision")
	}
	if _, err := call("merge_review", next); err != nil {
		t.Fatal("could not merge verified successor:", err)
	}
	if f.review.State != "landed" {
		t.Fatalf("review did not land: %+v", f.review)
	}
}

func TestScionClaimRenewalAfterTargetSaveFailure(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	dir := filepath.Join(t.TempDir(), "store")
	path := filepath.Join(dir, "im.json")
	if err := im.SaveBootstrap(path, h.im.Bootstrap()); err != nil {
		t.Fatal(err)
	}
	messages, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	h.im = messages
	remote.issues[1] = scionIssue{Number: 1, State: "open", Lane: "ready"}
	client := &reviewGuardClient{testScion: remote}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return client, nil }
	synctest.Test(t, func(t *testing.T) {
		var heartbeats atomic.Int32
		client.after = func(name string, _ map[string]any) {
			switch name {
			case "issue_claim":
				// Fail the first local write only after the remote claim succeeded.
				if err := os.Rename(dir, dir+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
					t.Fatal(err)
				}
			case "issue_claim_heartbeat":
				heartbeats.Add(1)
			}
		}
		shutdown := make(chan struct{})
		h.eventStreamShutdown = shutdown
		defer close(shutdown)
		work := func(op string) error {
			_, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: op, Number: 1}, false)
			return err
		}
		if err := work("claim"); err == nil || remote.claims != 1 {
			t.Fatalf("missing target save failure: %v (claims=%d)", err, remote.claims)
		}
		if err := work("deliver"); err == nil || !strings.Contains(err.Error(), "Retry claim") {
			t.Fatalf("delivery before target was persisted: %v", err)
		}
		synctest.Wait()
		time.Sleep(time.Minute + time.Second)
		synctest.Wait()
		if got := heartbeats.Load(); got != 1 {
			t.Fatalf("periodic heartbeats before retry=%d, want 1", got)
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir+".saved", dir); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := work("claim"); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		before := heartbeats.Load()
		time.Sleep(2*time.Minute + time.Second)
		synctest.Wait()
		if got := heartbeats.Load() - before; remote.claims != 1 || got != 2 {
			t.Fatalf("claims=%d periodic heartbeats=%d, want 1 and 2", remote.claims, got)
		}
		saved, err := im.NewServiceFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		restored, ok := saved.Room(room.ID)
		if !ok || restored.ScionIssueLinks[1].TargetRevision != remote.branches["trunk"] {
			t.Fatal("retry did not persist the target")
		}
		if err := work("release"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute + time.Second)
		synctest.Wait()
		if heartbeats.Load() != before+2 {
			t.Fatal("renewal continued after release")
		}
	})
}
