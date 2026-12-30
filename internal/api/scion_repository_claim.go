package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"csgclaw/internal/apitypes"
)

func explicitScionAssignee(c scionClient, agent string, assignees []string) bool {
	if session, ok := c.(scionAgentSession); ok {
		agent = session.identity.Subject
	}
	return agent != "" && slices.Contains(assignees, agent)
}

func (h *Handler) claimRepositoryScionIssue(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, key string, in scionWorkInput) (scionIssue, error) {
	if issue.Claim != nil {
		return issue, fmt.Errorf("issue #%d already has an active claim. Wait for release or expiry before claiming it", issue.Number)
	}
	if issue.State != "open" || issue.Lane != "ready" {
		return issue, errors.New("issue is not ready for a claim")
	}
	agentID := actor
	if remoteMember(room, actor).ID == "" {
		agentID = h.scionRoomAgentID(actor)
	}
	// An explicit assignment reserves the work. Otherwise Scion arbitrates
	// concurrent claims without writing an assignee on the issue.
	if len(issue.Assignees) > 0 && !explicitScionAssignee(c, agentID, issue.Assignees) {
		return issue, fmt.Errorf("issue #%d is assigned to another Scion identity. Ask the coordinator to check the assignment", issue.Number)
	}
	return h.startRepositoryClaim(ctx, c, room, actor, issue, key, in.SourceID, "issue_claim", map[string]any{"number": issue.Number, "agent_name": agentID}, in)
}

func (h *Handler) startRepositoryClaim(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, key, sourceID, operation string, args map[string]any, in scionWorkInput) (scionIssue, error) {
	target, revision, targetSource, err := resolveScionClaimTarget(ctx, c, room, issue, in)
	if err != nil {
		return issue, err
	}
	// Resume and reclaim must validate the same live source before consuming
	// the submission handle or taking ownership of the issue.
	link := room.ScionIssueLinks[issue.Number]
	reviewNumber := link.Review
	if operation == "issue_claim_resume" {
		reviewNumber = issue.Submission.Review
	} else if link.PendingReview.Head != "" && in.ReviewNumber > 0 {
		if reviewNumber != 0 && reviewNumber != in.ReviewNumber {
			return issue, errors.New("use the original pending review_number to reconcile this claim")
		}
		reviewNumber = in.ReviewNumber
	}
	var reusableReview scionDeliveryReview
	if reviewNumber > 0 {
		if err := c.Call(ctx, "review_get", map[string]any{"number": reviewNumber}, &reusableReview); err != nil {
			return issue, fmt.Errorf("inspect existing review #%d before claiming: %w", reviewNumber, err)
		}
		if reusableReview.Number != reviewNumber || operation == "issue_claim_resume" && reusableReview.State != "open" {
			return issue, errors.New("the existing review changed. Inspect review_status before claiming")
		}
	}
	pending := link.PendingReview
	if in.ConfirmNoReview {
		if operation != "issue_claim" || reviewNumber != 0 || pending.Head == "" || pending.ExpectedHead != "" || !expiredScionCreate(pending) {
			return issue, errors.New("confirm_no_review requires an expired, unconfirmed review creation without a review number")
		}
		if in.Branch != "" && in.Branch != pending.Branch {
			return issue, errors.New("reclaim the original source branch")
		}
		if err := verifyScionReviewAbsent(ctx, c, pending); err != nil {
			return issue, err
		}
	}
	var sourceHead string
	reconciled := 0
	if reusableReview.State == "open" || pending.Head != "" {
		sourceHead, err = verifyScionClaimSource(ctx, c, room, issue, reusableReview, target, revision, in)
		if err != nil {
			if pending.Head != "" && reviewNumber == 0 {
				return issue, fmt.Errorf("reconcile and retest the original branch, then claim with the existing review_number or confirm_no_review=true if creation expired without a review: %w", err)
			}
			if pending.Head != "" {
				return issue, fmt.Errorf("reconcile and retest the source, update the same review, then claim with its review_number: %w", err)
			}
			return issue, err
		}
		if pending.Head != "" && sourceHead != pending.Head {
			reconciled = reusableReview.Number
		}
	}
	inputs, err := repositoryInputVersions(ctx, c, room, issue)
	if err != nil {
		return issue, err
	}
	var response struct{ Claim scionLease }
	if err := c.Call(ctx, operation, args, &response); err != nil {
		return issue, err
	}
	lease := response.Claim
	if lease.Number != issue.Number || lease.Run == "" || lease.Fence <= 0 {
		return issue, errors.New("invalid Scion claim")
	}
	held := &conversationLease{owner: actor, sourceID: sourceID, lease: lease, touched: time.Now(), inputs: inputs, target: target, targetRevision: revision, targetSource: targetSource}
	if reusableReview.State == "open" {
		held.review, held.branch, held.base = reusableReview.Number, reusableReview.SourceBranch, reusableReview.Head
	}
	if pending.Head != "" && reconciled == 0 {
		// Pin the exact checkpoint or its verified, still-unreviewed successor.
		held.branch, held.lease.commit = pending.Branch, sourceHead
		held.createChecked = in.ConfirmNoReview
		if in.ConfirmNoReview && latestScionProgress(issue).Commit == sourceHead && sourceHead != pending.Head {
			pending.Head, pending.WorkspaceBase = sourceHead, ""
			pending.PreviousCheckpoint, pending.CheckpointCandidate, pending.CheckpointAgent = "", "", ""
			pending.PreviousCheckpointAt, pending.CheckpointStage = 0, ""
			if err := h.im.RecordScionPendingReview(room.ID, issue.Number, 0, target, pending); err != nil {
				_ = c.Call(ctx, "issue_claim_release", lease.args(), nil)
				return issue, err
			}
		}
	}
	// The room lock serializes claim creation and retries. Start renewal
	// exactly once with the new handle, before persisting the target.
	held.claimPending, held.reconciledReview = true, reconciled
	h.scionRooms.leases.Store(key, held)
	go h.renewConversationLease(room, key, held)
	if err := h.recordRepositoryClaim(room, issue, held); err != nil {
		return issue, err
	}
	claimed, err := scionGet(ctx, c, issue.Number)
	if err == nil {
		held.describeRepositoryClaim(&claimed, room.ScionRepository)
	}
	return claimed, err
}

// Only replay unfinished writes. A later claim retry must not clear a
// receipt or pending review created during delivery.
func (h *Handler) recordRepositoryClaim(room apitypes.Room, issue scionIssue, held *conversationLease) error {
	if !held.claimPending {
		return nil
	}
	if err := h.im.RecordScionTarget(room.ID, issue.Number, held.target, held.targetRevision, held.targetSource, held.reconciledReview, ""); err != nil {
		return fmt.Errorf("Scion claim is active. Retry claim to save its target: %w", err)
	}
	if err := h.im.RecordScionReceipt(room.ID, issue.Number, 0, ""); err != nil {
		return fmt.Errorf("Scion claim is active. Retry claim to reset its receipt: %w", err)
	}
	held.claimPending = false
	h.scionIssueEvent(room, held.owner, issue.Number, "claimed", held.lease.Run, issue.Title, "")
	return nil
}

func (held *conversationLease) describeRepositoryClaim(issue *scionIssue, repo string) {
	issue.Repository = repo
	issue.TargetBranch, issue.TargetRevision, issue.TargetSource = held.target, held.targetRevision, held.targetSource
	if held.lease.commit != "" {
		issue.SourceBranch, issue.SourceRevision = held.branch, held.lease.commit
	} else if held.published != "" {
		issue.SourceBranch, issue.SourceRevision = held.checkoutBranch, held.published
	} else if held.review > 0 {
		issue.SourceBranch, issue.SourceRevision = held.branch, held.base
	}
}

// An interrupted push can leave the review at its old head. A different
// source tip needs either verified review history or proof of non-creation.
func verifyScionClaimSource(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, review scionDeliveryReview, target, revision string, in scionWorkInput) (string, error) {
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return "", err
	}
	link := room.ScionIssueLinks[issue.Number]
	branch, head := review.SourceBranch, review.Head
	pending := link.PendingReview
	if pending.Head != "" {
		checkpoint := latestScionProgress(issue)
		checkpointMatches := checkpoint.Commit == pending.Head
		if pending.CheckpointCandidate != "" {
			checkpointMatches = matchesScionPendingCheckpoint(checkpoint, pending)
		} else if in.ConfirmNoReview && checkpoint.Commit == refs.Tip(pending.Branch) {
			checkpointMatches = true
		}
		if link.TargetBranch != target || checkpoint.Branch != pending.Branch || !checkpointMatches ||
			link.Review != 0 && link.Review != review.Number || issue.Submission != nil {
			return "", errors.New("the pending review no longer matches the issue checkpoint or target")
		}
		branch = pending.Branch
		switch {
		case in.ConfirmNoReview:
			head = refs.Tip(branch)
		case in.ReviewNumber == 0 || review.Head == pending.ExpectedHead:
			head = pending.Head
		}
	}
	awaitingPush := scionRevision.MatchString(pending.ExpectedHead) && review.Head == pending.ExpectedHead
	if review.Number > 0 && (review.State != "open" || !sameScionRepository(review, room.ScionRepository) || review.Target != target ||
		review.SourceBranch != branch || review.Head != head && !awaitingPush) {
		return "", errors.New("the existing review repository, branch or head does not match. Inspect the review before claiming")
	}
	if refs.Tip(target) != revision || branch == "" || branch == target || refs.Tip(branch) != head {
		return "", errors.New("the existing review repository, branch or head does not match. Inspect the review before claiming")
	}
	successor := pending.Head != "" && head != pending.Head
	if successor && review.Number > 0 {
		// A lost create has no saved number: the checkpoint must be revision
		// one. A failed push may instead have left the previous revision live.
		var from, to int
		for _, r := range review.Revisions {
			if r.Head == head {
				to = r.Revision
			}
			originalCreate := link.Review == 0 && r.Revision == 1 && r.Head == pending.Head
			originalPush := link.Review > 0 && (r.Head == pending.Head || r.Head == pending.ExpectedHead)
			if originalCreate || originalPush {
				from = r.Revision
			}
		}
		if from <= 0 || to <= from {
			return "", errors.New("the review history does not identify the pending delivery")
		}
	}
	if successor {
		if err := verifyScionTargetBase(ctx, c, pending.Head, head); err != nil {
			return "", fmt.Errorf("verify that the successor includes the pending commit: %w", err)
		}
	}
	if err := verifyScionTargetBase(ctx, c, revision, head); err != nil {
		return "", fmt.Errorf("existing review does not include target %q. Reconcile and retest before claiming: %w", target, err)
	}
	return head, nil
}

func resolveScionClaimTarget(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, in scionWorkInput) (string, string, string, error) {
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return "", "", "", err
	}
	link := room.ScionIssueLinks[issue.Number]
	existing := ""
	existingSource := "saved"
	reviewNumber := link.Review
	if issue.Submission != nil {
		reviewNumber = issue.Submission.Review
	}
	if reviewNumber > 0 {
		var review scionDeliveryReview
		if err := c.Call(ctx, "review_get", map[string]any{"number": reviewNumber}, &review); err != nil {
			return "", "", "", fmt.Errorf("inspect existing review #%d before choosing its target: %w", reviewNumber, err)
		}
		if review.Number != reviewNumber {
			return "", "", "", errors.New("Scion returned an unexpected review")
		}
		if review.State == "open" || review.State == "landed" || link.Receipt != "" {
			if review.Target == "" || refs.Tip(review.Target) == "" {
				return "", "", "", fmt.Errorf("existing review #%d has an unavailable target branch", reviewNumber)
			}
			existing = review.Target
			existingSource = "existing_review"
		}
	}
	if existing == "" && (link.Receipt != "" || link.PendingReview.Head != "") {
		existing = link.TargetBranch
	}
	target, source := in.Target, "explicit"
	if existing != "" {
		if target != "" && target != existing && !in.ConfirmTarget {
			return "", "", "", fmt.Errorf("existing review or delivery targets %q. Retry claim with target=%q or confirm_target=true to keep the existing target", existing, existing)
		}
		if target == "" || in.ConfirmTarget {
			target, source = existing, existingSource
		}
	} else if target == "" {
		target, source = refs.Default, "default"
	}
	if target == "" || refs.Tip(target) == "" {
		return "", "", "", errors.New("the selected target branch does not exist or cannot be read")
	}
	return target, refs.Tip(target), source, nil
}

// A review or downstream deliverable is valid only for the prerequisite
// revisions seen at claim time. Non-file prerequisites can have no commit.
func repositoryInputVersions(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue) (map[int]string, error) {
	inputs, err := readRepositoryInputs(ctx, c, room, issue)
	return inputs.versions, err
}

type scionInputs struct {
	versions     map[int]string
	lastNumber   int
	lastClosedAt int64
}

// All paths use the same verification. A retry on any prerequisite must
// identify the same transition to ready, regardless of relation order.
func readRepositoryInputs(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue) (scionInputs, error) {
	inputs := scionInputs{versions: make(map[int]string)}
	for _, r := range issue.Relations {
		if r.Kind != "blocked_by" {
			continue
		}
		source, err := scionGet(ctx, c, r.Number)
		if err != nil {
			return scionInputs{}, err
		}
		if !inScionRoomRepository(room, source.Repository) || source.State != "closed" || source.Reason != "completed" || source.Claim != nil {
			return scionInputs{}, fmt.Errorf("prerequisite #%d is not completed", r.Number)
		}
		link := room.ScionIssueLinks[r.Number]
		revision := linkedScionCheckpoint(source, link).Commit
		if revision == "" && (link.Receipt != "" || link.Review > 0 || len(source.Paths) > 0) {
			return scionInputs{}, fmt.Errorf("prerequisite #%d has no confirmed file revision", r.Number)
		}
		inputs.versions[r.Number] = revision
		if source.ClosedAt > inputs.lastClosedAt || (source.ClosedAt == inputs.lastClosedAt && r.Number > inputs.lastNumber) {
			inputs.lastNumber, inputs.lastClosedAt = r.Number, source.ClosedAt
		}
	}
	return inputs, nil
}

// When retrying a checkpoint, verify local inputs against the published
// commit. Never create a second commit just to retry a review request.
