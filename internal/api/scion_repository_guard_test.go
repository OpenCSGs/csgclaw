package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskconfig"
)

// Advance remote state at an exact operation boundary without timing a goroutine.
type reviewGuardClient struct {
	*testScion
	after func(string, map[string]any)
}

func (c *reviewGuardClient) Call(ctx context.Context, name string, args map[string]any, dest any) error {
	err := c.testScion.Call(ctx, name, args, dest)
	if err == nil && c.after != nil {
		c.after(name, args)
	}
	return err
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
