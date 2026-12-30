package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"csgclaw/internal/apitypes"
)

func lookupRepositoryReview(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	link := room.ScionIssueLinks[issue.Number]
	if in.Operation == "review_status" && issue.Claim != nil && link.Review > 0 && (in.ReviewNumber == 0 || in.ReviewNumber == link.Review) {
		latest := latestScionProgress(issue)
		return readScionDeliveryReview(ctx, c, room.ScionRepository, &conversationLease{review: link.Review, target: link.TargetBranch, branch: latest.Branch}, latest.Commit)
	}
	if issue.Claim != nil || checkpoint.Commit == "" && (issue.State != "open" || issue.Lane != "ready" || link.Review == 0 || link.Receipt == "") {
		return review, errors.New("complete a repository delivery before reviewing it")
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return review, err
	}
	target := link.TargetBranch
	if target == "" {
		target = refs.Default
	}
	if refs.Tip(target) == "" {
		return review, errors.New("the delivery target branch no longer exists or cannot be read")
	}
	number := link.Review
	if issue.Submission != nil {
		number = issue.Submission.Review
	}
	if in.ReviewNumber > 0 && in.Operation != "open_review" {
		if number > 0 && number != in.ReviewNumber {
			return review, errors.New("review_number does not match the issue's current review")
		}
		number = in.ReviewNumber
	}
	if in.Operation == "open_review" && number == 0 {
		review, err = createRepositoryReview(ctx, c, room.ScionRepository, issue, refs, target, checkpoint, nil)
	} else {
		if number <= 0 {
			return review, errors.New("provide review_number for this repository issue")
		}
		err = c.Call(ctx, "review_get", map[string]any{"number": number}, &review)
		if err == nil && review.Number != number {
			return review, errors.New("Scion returned an unexpected review")
		}
	}
	if err != nil {
		return review, err
	}
	if review.Number <= 0 || !scionRevision.MatchString(review.Head) || review.Target != target ||
		review.SourceBranch != "" && checkpoint.Branch != "" && review.SourceBranch != checkpoint.Branch ||
		!sameScionRepository(review, room.ScionRepository) {
		return review, errors.New("the review does not match this issue's delivery and target")
	}
	if review.Head != checkpoint.Commit {
		if err := verifyScionReviewUpdate(ctx, c, room, issue, &review, refs, target); err != nil {
			return review, err
		}
	}
	if err := review.Resolve(review.Head); err != nil {
		return review, err
	}
	if in.ReviewRevision > 0 && in.ReviewRevision != review.Revision {
		return review, errors.New("the review revision changed. Refresh review_status and recheck the diff")
	}
	review.URL = fmt.Sprintf("%s/%s/reviews/%d", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), review.Number)
	return review, nil
}

func (h *Handler) repositoryScionReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (scionDeliveryReview, error) {
	review, err := lookupRepositoryReview(ctx, c, room, issue, checkpoint, in)
	if err != nil {
		return review, err
	}
	if review.RequiresVerification {
		if in.Operation == "merge_review" {
			return review, review.CheckVerified()
		}
		return review, nil
	}
	if review.Head != checkpoint.Commit {
		if review.State == "landed" {
			link := room.ScionIssueLinks[issue.Number]
			if err := h.im.RecordScionLandedHead(room.ID, issue.Number, link, scionReceipt(latestScionProgress(issue)), review.Head); err != nil {
				return review, err
			}
		}
		if in.Operation == "merge_review" && review.State == "open" && in.Revision != review.Head {
			return review, fmt.Errorf("review #%d advanced. Inspect and test head %s, then pass that full revision to merge_review", review.Number, review.Head)
		}
	}
	// A recovery turn can see a tracked submission after the original
	// delivery lost its response. Save the verified reference before landing
	// retires that submission and the board goes back to ready.
	if review.Head == checkpoint.Commit && issue.Submission != nil && issue.Submission.Review == review.Number && checkpoint.Created > 0 && (review.State == "open" || review.State == "landed") {
		if err := h.im.RecordScionReceipt(room.ID, issue.Number, review.Number, scionReceipt(checkpoint)); err != nil {
			return review, err
		}
	}
	if in.Operation != "merge_review" || review.State == "landed" {
		return review, nil
	}
	if review.State != "open" {
		return review, errors.New("the delivery review is closed")
	}
	if in.Revision != "" && in.Revision != review.Head {
		return review, errors.New("inspect the current review head before merging")
	}
	if h.im.ScionFlowApprovalPending(room.ScionRepository, issue.Number, review.Head) {
		return review, errors.New("the flow stage is awaiting human approval")
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return review, err
	}
	if err := verifyScionTargetBase(ctx, c, refs.Tip(review.Target), review.Head); err != nil {
		return review, err
	}
	if _, delegated := c.(scionAgentSession); delegated {
		if err := h.upgradeLegacyScionGrant(ctx, room, actor); err != nil {
			return review, err
		}
	}
	queued, err := review.Land(ctx, c, "land-"+scionKey(room.ScionRepository, review.Head, review.Number))
	if err != nil {
		return review, err
	}
	next, err := h.repositoryScionReview(ctx, c, room, actor, issue, checkpoint, scionWorkInput{Operation: "review_status", ReviewNumber: review.Number})
	next.Queued = queued && next.State != "landed"
	return next, err
}
