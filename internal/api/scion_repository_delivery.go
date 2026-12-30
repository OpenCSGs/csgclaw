package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/scion/publication"
	scnreview "csgclaw/internal/scion/review"
)

// A branch-only completion, or a landed review, may leave an open issue in
// ready. Never infer success from a heartbeat left by an abandoned claim.
func scionReceipt(p scionProgress) string {
	return scionContentDigest(fmt.Sprintf("%s\x00%s\x00%d", p.Branch, p.Commit, p.Created))
}

func linkedScionCheckpoint(issue scionIssue, link apitypes.ScionIssueLink) scionProgress {
	p := repositoryScionCheckpoint(issue)
	if issue.State == "open" && issue.Lane == "ready" && issue.Claim == nil && issue.Submission == nil && link.Receipt != "" {
		p = latestScionProgress(issue)
		for _, event := range issue.Timeline {
			if event.Kind == "reopened" && event.Created >= p.Created {
				return scionProgress{}
			}
		}
		if p.Created <= 0 || link.Receipt != scionReceipt(p) {
			return scionProgress{}
		}
	}
	if link.Review > 0 && issue.Submission == nil && p.Commit != "" && scionRevision.MatchString(link.LandedHead) && link.Receipt == scionReceipt(p) {
		p.Commit = link.LandedHead
	}
	return p
}

// Resolve an active review for a single issue without changing the submitted
// checkpoint. A read or handoff must not implicitly approve a newer revision.
func repositoryDeliveryRevision(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue) (string, error) {
	link := room.ScionIssueLinks[issue.Number]
	checkpoint := linkedScionCheckpoint(issue, link)
	if link.Review == 0 || link.Receipt == "" || issue.Claim != nil || issue.State != "open" ||
		issue.Submission == nil && issue.Lane != "ready" {
		return checkpoint.Commit, nil
	}
	review, err := lookupRepositoryReview(ctx, c, room, issue, checkpoint, scionWorkInput{Operation: "review_status"})
	if err != nil {
		return "", err
	}
	return review.Head, nil
}

// A push after issue_claim_submit can advance the same review without moving
// the issue's progress. A later native heartbeat can also obscure the original
// receipt. Neither a branch tip nor a heartbeat alone proves a delivery.
func verifyScionReviewUpdate(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, review *scionDeliveryReview, refs scionRefs, target string) error {
	link := room.ScionIssueLinks[issue.Number]
	mismatch := errors.New("the review does not match this issue's delivery and target")
	if link.Review != review.Number || link.Receipt == "" || link.LandedHead != "" ||
		review.SourceBranch == "" || review.SourceBranch == target {
		return mismatch
	}
	var original scionProgress
	for _, p := range issue.Progress {
		if p.Created > 0 && p.Branch == review.SourceBranch && scionRevision.MatchString(p.Commit) && scionReceipt(p) == link.Receipt {
			original = p
			break
		}
	}
	latest := latestScionProgress(issue)
	if original.Commit == "" || original.Commit == review.Head || latest.Branch != original.Branch ||
		latest != original && latest.Commit != review.Head {
		return mismatch
	}
	for _, event := range issue.Timeline {
		if event.Kind == "reopened" && event.Created >= original.Created {
			return mismatch
		}
	}
	if err := review.Resolve(original.Commit); err != nil {
		return err
	}
	switch review.State {
	case "open":
		// A branch-only delivery can acquire a review later, without a
		// Scion submission. Its saved receipt and linked review provide
		// the same binding to the original checkpoint.
		submitted := issue.Submission != nil && issue.Submission.Review == review.Number
		branchOnly := issue.Submission == nil && issue.State == "open" && issue.Lane == "ready" && issue.Claim == nil
		tip := refs.Tip(original.Branch)
		if (!submitted && !branchOnly) || (tip != review.Head && tip != original.Commit) {
			return mismatch
		}
	case "landed":
		if !scionRevision.MatchString(review.Landed) {
			return mismatch
		}
	default:
		return mismatch
	}
	var ancestry struct{ Bases []string }
	if err := c.Call(ctx, "merge_base", map[string]any{"a": original.Commit, "b": review.Head}, &ancestry); err != nil {
		return err
	}
	if len(ancestry.Bases) != 1 || !scionRevision.MatchString(ancestry.Bases[0]) {
		return mismatch
	}
	// A server-side rebase may replace every commit. Retain the binding
	// but require explicit verification before it can change the receipt.
	if ancestry.Bases[0] != original.Commit {
		review.RequiresVerification = link.VerifiedHead != review.Head || link.VerifiedRevision != review.Revision
	} else if review.State == "open" && refs.Tip(original.Branch) != review.Head {
		return mismatch
	}
	return nil
}

func verifyScionTargetBase(ctx context.Context, c scionClient, targetRevision, deliveryRevision string) error {
	return publication.VerifyBase(ctx, c, targetRevision, deliveryRevision)
}

func sameScionRepository(r scionDeliveryReview, repo string) bool {
	return r.InRepository(repo)
}

// A separate review push may still be needed after publishing the branch.
// Accept only the pinned head or the exact candidate being delivered.
func readScionDeliveryReview(ctx context.Context, c scionClient, repo string, held *conversationLease, candidate string) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	if err := c.Call(ctx, "review_get", map[string]any{"number": held.review}, &review); err != nil {
		return review, fmt.Errorf("verify review #%d before delivery: %w", held.review, err)
	}
	if review.Number != held.review || review.State != "open" || !sameScionRepository(review, repo) ||
		review.Target != held.target || review.SourceBranch != held.branch || !scionRevision.MatchString(review.Head) ||
		review.Head != candidate && (review.Head != held.base || held.submitting) {
		return review, errors.New("the pending review or branch changed. Inspect it before retrying")
	}
	return review, nil
}

func verifyScionPublicationRefs(ctx context.Context, c scionClient, held *conversationLease) error {
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return err
	}
	if refs.Tip(held.branch) != held.lease.commit {
		return errors.New("the published branch changed. Inspect it before retrying")
	}
	// Only retrying an already attempted submission can use an older target.
	if tip := refs.Tip(held.target); tip == "" || tip != held.targetRevision && !held.submitting {
		return fmt.Errorf("target branch %q advanced during delivery. Reconcile its latest revision and retest before retrying", held.target)
	}
	return nil
}

func createRepositoryReview(ctx context.Context, c scionClient, repo string, issue scionIssue, refs scionRefs, target string, p scionProgress, lease *scionLease) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	if target == "" || target == p.Branch || refs.Tip(target) == "" || refs.Tip(p.Branch) != p.Commit {
		return review, errors.New("verify the delivery branch and target before opening a review")
	}
	proposal := scnreview.Proposal{
		Repository: repo, Version: publication.Version{Branch: p.Branch, Head: p.Commit, Target: target},
		Title: cmp.Or(issue.Title, fmt.Sprintf("Issue #%d", issue.Number)), Description: fmt.Sprintf("Refs #%d", issue.Number), RequestID: scionKey(repo, target+"/"+p.Commit, issue.Number),
	}
	if lease != nil {
		proposal.IssueGuard = lease.guard(issue.Number)
	}
	return proposal.Create(ctx, c)
}

func (lease *scionLease) guard(number int) map[string]any {
	return map[string]any{"issue_number": number, "run_id": lease.Run, "fencing_token": lease.Fence}
}

// Like the original claim, keep this capability only in memory. It may only
// be used by the submitter on an explicit request to resume editing.
type scionReviewHandle struct {
	scionLease
	Review int    `json:"review"`
	Head   string `json:"head"`
	Branch string `json:"branch"`
	Target string `json:"target"`
	owner  string
}

func (held *conversationLease) pendingScionReview() apitypes.ScionPendingReview {
	pending := apitypes.ScionPendingReview{Branch: held.branch, Head: held.lease.commit}
	if held.workspaceDigest != "" {
		pending.WorkspaceBase = held.base
	}
	if held.review > 0 {
		pending.ExpectedHead = held.base
	} else {
		pending.Owner, pending.CreatedAt = held.owner, time.Now().UnixMilli()
	}
	return pending
}

func expiredScionCreate(pending apitypes.ScionPendingReview) bool {
	return time.Since(time.UnixMilli(pending.CreatedAt)) >= 24*time.Hour
}

// Never infer absence from a missing or partial response. Check all states
// and targets: a review may have advanced, been closed or been retargeted.
func verifyScionReviewAbsent(ctx context.Context, c scionClient, pending apitypes.ScionPendingReview) error {
	var list struct {
		Reviews   []scionDeliveryReview `json:"reviews"`
		Truncated *bool                 `json:"truncated"`
	}
	if err := c.Call(ctx, "review_list", map[string]any{"state": "all", "limit": 2000}, &list); err != nil {
		return err
	}
	if list.Reviews == nil || list.Truncated == nil || *list.Truncated {
		return errors.New("cannot rule out an existing review from an incomplete review list")
	}
	for _, review := range list.Reviews {
		if review.Number <= 0 || !scionRevision.MatchString(review.Head) {
			return errors.New("cannot verify a malformed review list")
		}
		if review.SourceBranch == pending.Branch || review.Head == pending.Head {
			return fmt.Errorf("inspect possible existing review #%d and retry with its review_number", review.Number)
		}
	}
	return nil
}

// Reuse the same request ID with a fresh claim guard. Once it expires,
// require an existing review number or explicit, verified non-creation.
func (h *Handler) createOrRecoverScionReview(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, in scionWorkInput) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	commit := held.lease.commit
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return review, err
	}
	if refs.Tip(held.target) != held.targetRevision {
		return review, fmt.Errorf("target branch %q advanced during delivery. Reconcile and retest before opening a review", held.target)
	}
	if refs.Tip(held.branch) != commit {
		return review, errors.New("the published branch changed. Inspect it before retrying")
	}
	if err := verifyScionTargetBase(ctx, c, held.targetRevision, commit); err != nil {
		return review, err
	}
	link := room.ScionIssueLinks[issue.Number]
	pending := link.PendingReview
	number := in.ReviewNumber
	replay := pending.Head != ""
	if replay {
		if link.TargetBranch != held.target || pending.Branch != held.branch || pending.Head != commit || link.Review != 0 {
			return review, errors.New("the pending review request changed. Inspect the original delivery")
		}
		expired := expiredScionCreate(pending)
		if number == 0 && !expired && pending.Owner != held.owner {
			return review, errors.New("only the original caller can replay review creation. Inspect Scion and supply the existing review_number")
		}
		if number == 0 && expired {
			if !in.ConfirmNoReview && !held.createChecked {
				return review, errors.New("cannot safely replay review creation. Inspect Scion and retry deliver with the existing review_number, or confirm_no_review=true if none exists")
			}
			if err := verifyScionReviewAbsent(ctx, c, pending); err != nil {
				return review, err
			}
			if err := verifyScionPublicationRefs(ctx, c, held); err != nil {
				return review, err
			}
			replay = false
		}
	}
	if !replay {
		next := held.pendingScionReview()
		if pending.WorkspaceBase != "" {
			next.WorkspaceBase = pending.WorkspaceBase
		}
		if err := h.im.RecordScionPendingReview(room.ID, issue.Number, 0, held.target, next); err != nil {
			return review, err
		}
	}
	if !replay || number == 0 {
		review, err = createRepositoryReview(ctx, c, room.ScionRepository, issue, refs, held.target, scionProgress{Branch: held.branch, Commit: commit}, &held.lease)
		if err != nil || !replay {
			return review, err
		}
		number = review.Number
	}
	// A replay may return the original response rather than the live review.
	current := &conversationLease{review: number, target: held.target, branch: held.branch}
	return readScionDeliveryReview(ctx, c, room.ScionRepository, current, commit)
}

// An uncertain heartbeat may have persisted either checkpoint. Save both
// possibilities before the write so a later claim can verify the outcome.
func matchesScionPendingCheckpoint(checkpoint scionProgress, pending apitypes.ScionPendingReview) bool {
	if checkpoint.Branch != pending.Branch || checkpoint.Created <= 0 {
		return false
	}
	return scionReceipt(checkpoint) == pending.PreviousCheckpoint ||
		pending.CheckpointCandidate != "" && checkpoint.Commit == pending.CheckpointCandidate && checkpoint.Agent == pending.CheckpointAgent &&
			checkpoint.Stage == pending.CheckpointStage && checkpoint.Created > pending.PreviousCheckpointAt
}

func (h *Handler) checkpointRepositoryDelivery(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, stage, progress string) error {
	lease := &held.lease
	if lease.checkpointed {
		return nil
	}
	link := room.ScionIssueLinks[issue.Number]
	pending := link.PendingReview
	checkpoint := latestScionProgress(issue)
	// A staged review of the same head already has a verified progress
	// record. Formal submission need not emit the same checkpoint again.
	if held.review > 0 && held.base == lease.commit && pending.Head == "" && checkpoint.Created > 0 &&
		checkpoint.Commit == lease.commit && checkpoint.Branch == held.branch && checkpoint.Stage == stage &&
		checkpoint.Agent == h.scionRoomAgentID(held.owner) && checkpoint.Summary == progress {
		lease.checkpointed = true
		return nil
	}
	if pending.CheckpointCandidate != "" {
		if pending.CheckpointCandidate != lease.commit || !matchesScionPendingCheckpoint(checkpoint, pending) {
			return errors.New("the pending checkpoint changed. Inspect the issue before retrying")
		}
		// The candidate may have been published as text (impl) and
		// retried as a branch delivery (review). Keep its original stage.
		stage = pending.CheckpointStage
		if checkpoint.Commit == lease.commit && checkpoint.Stage == stage &&
			checkpoint.Agent == pending.CheckpointAgent && checkpoint.Created > pending.PreviousCheckpointAt {
			if held.createChecked && pending.Head != lease.commit {
				pending.Head, pending.WorkspaceBase = lease.commit, ""
				pending.PreviousCheckpoint, pending.CheckpointCandidate, pending.CheckpointAgent = "", "", ""
				pending.PreviousCheckpointAt, pending.CheckpointStage = 0, ""
				if err := h.im.RecordScionPendingReview(room.ID, issue.Number, held.review, held.target, pending); err != nil {
					return err
				}
				link.PendingReview = pending
				room.ScionIssueLinks[issue.Number] = link
			}
			lease.checkpointed = true
			return nil
		}
	}
	if pending.CheckpointCandidate == "" && (held.review > 0 && held.base != lease.commit || held.createChecked && pending.Head != lease.commit) {
		if checkpoint.Branch != held.branch || checkpoint.Created <= 0 || checkpoint.Commit == "" {
			return errors.New("the previous checkpoint is unavailable. Inspect the issue before retrying")
		}
		if held.review > 0 && pending.Head == "" {
			pending = held.pendingScionReview()
		}
		pending.PreviousCheckpoint = scionReceipt(checkpoint)
		pending.PreviousCheckpointAt = checkpoint.Created
		pending.CheckpointCandidate = lease.commit
		pending.CheckpointAgent = h.scionRoomAgentID(held.owner)
		pending.CheckpointStage = stage
		if err := h.im.RecordScionPendingReview(room.ID, issue.Number, held.review, held.target, pending); err != nil {
			return err
		}
		link.PendingReview = pending
		room.ScionIssueLinks[issue.Number] = link
	}
	args := lease.args()
	args["stage"], args["progress"], args["branch"], args["commit"] = stage, progress, held.branch, lease.commit
	heartbeatErr := c.Call(ctx, "issue_claim_heartbeat", args, nil)
	confirmed := heartbeatErr == nil
	if !confirmed {
		current, err := scionGet(ctx, c, issue.Number)
		if err == nil {
			checkpoint := latestScionProgress(current)
			if checkpoint.Created <= latestScionProgress(issue).Created || checkpoint.Branch != held.branch ||
				checkpoint.Commit != lease.commit || checkpoint.Stage != stage || checkpoint.Agent != h.scionRoomAgentID(held.owner) {
				return heartbeatErr
			}
			confirmed = true
		}
	}
	if confirmed && held.createChecked && pending.Head != lease.commit {
		// Keep the create expired until the final absence check passes.
		pending.Head, pending.WorkspaceBase = lease.commit, ""
		pending.PreviousCheckpoint, pending.CheckpointCandidate, pending.CheckpointAgent = "", "", ""
		pending.PreviousCheckpointAt, pending.CheckpointStage = 0, ""
		if err := h.im.RecordScionPendingReview(room.ID, issue.Number, held.review, held.target, pending); err != nil {
			return err
		}
		link.PendingReview = pending
		room.ScionIssueLinks[issue.Number] = link
	}
	lease.checkpointed = confirmed
	return heartbeatErr
}

// Submit while the claim is active. Reuse an existing review if the first
// submission failed between review_create and issue_claim_submit.
func (h *Handler) publishRepositoryReview(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, in scionWorkInput) (scionDeliveryReview, error) {
	repo := room.ScionRepository
	commit := held.lease.commit
	var review scionDeliveryReview
	var err error
	if held.review == 0 {
		review, err = h.createOrRecoverScionReview(ctx, c, room, issue, held, in)
	} else {
		review, err = readScionDeliveryReview(ctx, c, repo, held, commit)
		if err == nil && review.Head != commit {
			if err := verifyScionPublicationRefs(ctx, c, held); err != nil {
				return review, err
			}
			proposal := scnreview.Proposal{
				Repository: repo, Version: publication.Version{Branch: held.branch, Head: commit, Target: held.target},
				RequestID: scionKey(repo, "review-push/"+commit, issue.Number), IssueGuard: held.lease.guard(issue.Number),
			}
			if err = proposal.Push(ctx, c, review); err == nil {
				review, err = readScionDeliveryReview(ctx, c, repo, held, commit)
			}
			if err == nil && review.Head != commit {
				err = errors.New("Scion did not confirm the resumed review head")
			}
		}
	}
	if err != nil {
		return review, fmt.Errorf("published %s at %s. Inspect the review before retrying deliver with the same inputs: %w", held.branch, commit, err)
	}
	if review.State != "open" {
		return review, fmt.Errorf("review #%d is not open", review.Number)
	}
	held.review = review.Number
	// The review outlives the lease even if submission fails. Only a
	// confirmed delivery may add a receipt to this reference.
	if err := h.im.RecordScionTarget(room.ID, issue.Number, held.target, held.targetRevision, held.targetSource, review.Number, ""); err != nil {
		return review, err
	}
	if err := verifyScionPublicationRefs(ctx, c, held); err != nil {
		return review, err
	}
	return review, nil
}

func (h *Handler) submitRepositoryReview(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, in scionWorkInput) (scionReviewHandle, error) {
	var response struct {
		Submission scionReviewHandle `json:"submission"`
	}
	review, err := h.publishRepositoryReview(ctx, c, room, issue, held, in)
	if err != nil {
		return response.Submission, err
	}
	if review.Draft {
		return response.Submission, errors.New("mark the draft ready in Scion before submitting")
	}
	commit := held.lease.commit
	held.submitting = true
	args := held.lease.args()
	args["review"] = review.Number
	if err := c.Call(ctx, "issue_claim_submit", args, &response); err != nil {
		// A lost reply can still have retired the work handle.
		current, inspectErr := scionGet(ctx, c, issue.Number)
		if inspectErr != nil || current.Submission == nil || current.Submission.Review != held.review {
			return scionReviewHandle{}, fmt.Errorf("inspect issue #%d and review #%d before retrying this delivery: %w", issue.Number, held.review, err)
		}
	}
	response.Submission.Review = review.Number
	response.Submission.Head = commit
	response.Submission.Branch = held.branch
	response.Submission.Target = held.target
	return response.Submission, nil
}

func (h *Handler) finishRepositoryDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, held *conversationLease, in scionWorkInput) (scionIssue, error) {
	if in.Outcome == "branch_only" && room.ScionIssueLinks[issue.Number].PendingReview.Head != "" {
		return issue, errors.New("a review request is pending. Retry the original review delivery")
	}
	if in.Outcome == "branch_only" && held.review > 0 {
		return issue, fmt.Errorf("review #%d already exists. Retry the review submission", held.review)
	}
	commit, err := h.deliverRepositoryScionIssue(ctx, c, room, issue, held, in)
	if err != nil {
		return issue, err
	}
	var s scionReviewHandle
	if in.Outcome == "branch_only" {
		if err := verifyScionPublicationRefs(ctx, c, held); err != nil {
			return issue, err
		}
		err = c.Call(ctx, "issue_claim_complete", held.lease.args(), nil)
	} else {
		s, err = h.submitRepositoryReview(ctx, c, room, issue, held, in)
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
	return h.confirmRepositoryDelivery(ctx, c, room, actor, current, p, held.target)
}

// Also used when a retry finds that submission succeeded but the first
// readback failed. Only publish the event after verifying this exact review.

func (h *Handler) confirmRepositoryDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, p scionProgress, target string) (scionIssue, error) {
	reviewNumber := 0
	if issue.Submission != nil {
		reviewNumber = issue.Submission.Review
	}
	link := room.ScionIssueLinks[issue.Number]
	link.Receipt, link.Review, link.TargetBranch = scionReceipt(p), reviewNumber, target
	if room.ScionIssueLinks == nil {
		room.ScionIssueLinks = make(map[int]apitypes.ScionIssueLink)
	}
	room.ScionIssueLinks[issue.Number] = link
	if issue.Submission != nil {
		review, err := h.repositoryScionReview(ctx, c, room, actor, issue, p, scionWorkInput{Operation: "review_status", ReviewNumber: issue.Submission.Review})
		if err != nil {
			return issue, err
		}
		if review.State != "open" && review.State != "landed" {
			return issue, errors.New("the submitted review is closed. Inspect it before retrying")
		}
		if err := h.im.RecordScionDelivery(room.ID, issue.Number, review.Number, scionReceipt(p), target); err != nil {
			return issue, err
		}
		issue.WorkspaceReview = review.Number
	} else if err := h.im.RecordScionDelivery(room.ID, issue.Number, 0, scionReceipt(p), target); err != nil {
		return issue, err
	}
	issue.WorkspaceCommit = p.Commit
	h.scionIssueEvent(room, actor, issue.Number, "delivered", p.Commit, issue.Title, "")
	return issue, nil
}
