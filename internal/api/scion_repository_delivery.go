package api

import (
	"context"
	"errors"
	"fmt"

	"csgclaw/internal/apitypes"
)

// A branch-only completion, or a landed review, may leave an open issue in
// ready. Never infer success from a heartbeat left by an abandoned claim.
func scionReceipt(p scionProgress) string {
	return scionContentDigest(fmt.Sprintf("%s\x00%s\x00%d", p.Branch, p.Commit, p.Created))
}

func linkedScionCheckpoint(issue scionIssue, link apitypes.ScionIssueLink) scionProgress {
	if issue.State == "open" && issue.Lane == "ready" && issue.Claim == nil && issue.Submission == nil && link.Receipt != "" {
		p := latestScionProgress(issue)
		for _, event := range issue.Timeline {
			if event.Kind == "reopened" && event.Created >= p.Created {
				return scionProgress{}
			}
		}
		if p.Created > 0 && link.Receipt == scionReceipt(p) {
			return p
		}
	}
	return repositoryScionCheckpoint(issue)
}

func createRepositoryReview(ctx context.Context, c scionClient, repo string, issue scionIssue, refs scionRefs, p scionProgress, lease *scionLease) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	if refs.Default == "" || refs.Default == p.Branch || refs.tip(p.Branch) != p.Commit {
		return review, errors.New("verify the delivery branch and target before opening a review")
	}
	args := map[string]any{
		"head": p.Commit, "source_branch": p.Branch, "target": refs.Default,
		"title": issue.Title, "description": fmt.Sprintf("Refs #%d", issue.Number),
		"request_id": scionKey(repo, p.Commit, issue.Number),
	}
	if lease != nil {
		args["issue_guard"] = map[string]any{"issue_number": issue.Number, "run_id": lease.Run, "fencing_token": lease.Fence}
	}
	err := c.Call(ctx, "review_create", args, &review)
	if err == nil && (review.Number <= 0 || review.Head != p.Commit || review.Target != refs.Default) {
		return review, errors.New("the review does not match this issue's delivery and target")
	}
	return review, err
}

// Like the original claim, keep this capability only in memory. It may only
// be used by the submitter on an explicit request to resume editing.
type scionReviewHandle struct {
	scionLease
	Review int    `json:"review"`
	Head   string `json:"head"`
	owner  string
}

// Submit while the claim is active. Reuse an existing review if the first
// submission failed between review_create and issue_claim_submit.
func submitRepositoryReview(ctx context.Context, c scionClient, repo string, issue scionIssue, held *conversationLease) (scionReviewHandle, error) {
	var response struct {
		Submission scionReviewHandle `json:"submission"`
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return response.Submission, err
	}
	commit := held.lease.commit
	var review scionDeliveryReview
	if held.review == 0 {
		review, err = createRepositoryReview(ctx, c, repo, issue, refs, scionProgress{Branch: held.branch, Commit: commit}, &held.lease)
	} else {
		err = c.Call(ctx, "review_get", map[string]any{"number": held.review}, &review)
		if err == nil && (review.Number != held.review || review.Head != commit || review.Target != refs.Default || refs.tip(held.branch) != commit) {
			return response.Submission, errors.New("the pending review or branch changed. Inspect it before retrying")
		}
	}
	if err != nil {
		return response.Submission, fmt.Errorf("published %s at %s. Inspect the review before retrying deliver with the same inputs: %w", held.branch, commit, err)
	}
	if review.State != "open" {
		return response.Submission, fmt.Errorf("review #%d is not open", review.Number)
	}
	held.review = review.Number
	args := held.lease.args()
	args["review"] = review.Number
	if err := c.Call(ctx, "issue_claim_submit", args, &response); err != nil {
		// A lost reply can still have retired the work handle.
		current, inspectErr := scionGet(ctx, c, issue.Number)
		if inspectErr != nil || current.Submission == nil || current.Submission.Review != held.review {
			return scionReviewHandle{}, fmt.Errorf("inspect issue #%d and review #%d before retrying this delivery: %w", issue.Number, held.review, err)
		}
	}
	return response.Submission, nil
}

func (h *Handler) finishRepositoryDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, held *conversationLease, in scionWorkInput) (scionIssue, error) {
	if in.Outcome == "branch_only" && held.review > 0 {
		return issue, fmt.Errorf("review #%d already exists. Retry the review submission", held.review)
	}
	commit, err := h.deliverRepositoryScionIssue(ctx, c, room.ScionRepository, issue, held, in)
	if err != nil {
		return issue, err
	}
	var s scionReviewHandle
	if in.Outcome == "branch_only" {
		err = c.Call(ctx, "issue_claim_complete", held.lease.args(), nil)
	} else {
		s, err = submitRepositoryReview(ctx, c, room.ScionRepository, issue, held)
	}
	if err != nil {
		return issue, err
	}
	held.lease.finished = true
	key := scionKey(room.ID, "issue", issue.Number)
	h.scionRooms.leases.Delete(key)
	if s.Review > 0 && s.Review == held.review && s.Head == commit && s.Number == issue.Number && s.Run != "" && s.Fence > 0 {
		s.owner = actor
		h.scionRooms.leases.Store(key, s)
	}
	current, err := scionGet(ctx, c, issue.Number)
	if err != nil {
		return issue, err
	}
	p := latestScionProgress(current)
	if current.Claim != nil || p.Commit != commit || p.Branch != held.branch || p.Created <= 0 {
		return current, fmt.Errorf("issue #%d did not confirm the submitted branch and revision. Inspect it before retrying", issue.Number)
	}
	if held.review > 0 {
		if current.Submission == nil || current.Submission.Review != held.review || !scionDeliveryConfirmed(current) {
			return current, fmt.Errorf("issue #%d has not confirmed submission of review #%d. Inspect the existing review", issue.Number, held.review)
		}
	} else if current.Submission != nil || !(current.State == "open" && current.Lane == "ready" || scionDeliveryConfirmed(current)) {
		return current, errors.New("branch completion was not confirmed by Scion")
	}
	return h.confirmRepositoryDelivery(ctx, c, room, actor, current, p)
}

// Also used when a retry finds that submission succeeded but the first
// readback failed. Only publish the event after verifying this exact review.
func (h *Handler) confirmRepositoryDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, p scionProgress) (scionIssue, error) {
	if issue.Submission != nil {
		review, err := h.repositoryScionReview(ctx, c, room, actor, issue, p, scionWorkInput{Operation: "review_status", ReviewNumber: issue.Submission.Review})
		if err != nil {
			return issue, err
		}
		if review.State != "open" && review.State != "landed" {
			return issue, errors.New("the submitted review is closed. Inspect it before retrying")
		}
		issue.WorkspaceReview = review.Number
	} else if err := h.im.RecordScionReceipt(room.ID, issue.Number, 0, scionReceipt(p)); err != nil {
		return issue, err
	}
	issue.WorkspaceCommit = p.Commit
	h.scionIssueEvent(room, actor, issue.Number, "delivered", p.Commit, issue.Title, "")
	return issue, nil
}
