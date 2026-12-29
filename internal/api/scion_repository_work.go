package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

func usesRepositoryScionIssues(room apitypes.Room) bool {
	return room.IsScion() && room.Flow == nil
}

// Keep the live lease and topic references locally. Scion owns assignment,
// progress, checkpoints, review status and dependency state.
func (h *Handler) repositoryScionWork(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput) (any, error) {
	if in.Number <= 0 {
		return nil, errors.New("provide a repository issue number")
	}
	if in.Operation == "comment" {
		return h.commentScionIssue(ctx, c, room, actor, in)
	}
	issue, err := scionGet(ctx, c, in.Number)
	if err != nil {
		return nil, err
	}
	if issue.State == "closed" && issue.Reason == "not_planned" {
		return nil, fmt.Errorf("issue #%d was cancelled. Stop work and do not hand it off", issue.Number)
	}
	coordinator := h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID)
	link := room.ScionIssueLinks[issue.Number]
	if room.ScionRemoteTasks[issue.Number].Active() && in.Operation == "assign" {
		return nil, errors.New("cancel the remote task before reassignment")
	}
	if link.StopSourceID != "" && (in.Operation == "assign" || in.Operation == "claim" || in.Operation == "resume") {
		message, ok := h.im.MessageBody(room.ID, in.SourceID)
		user, human := h.im.User(message.SenderID)
		if !ok || !human || message.RoomSequence <= link.RetiredThrough || message.Event != nil ||
			(user.Role != "admin" && user.Role != "user" && user.Role != "human") {
			return nil, errors.New("the user stopped this work. Wait for a new human request before restarting it")
		}
	}
	if !coordinator && link.RetiredThrough != 0 {
		message, ok := h.im.MessageBody(room.ID, in.SourceID)
		if !ok || message.RoomSequence <= link.RetiredThrough {
			return nil, errors.New("this execution was superseded. Use the new handoff to claim the issue")
		}
	}
	if in.Operation == "assign" {
		if !coordinator {
			return nil, errors.New("only the room coordinator can assign a repository issue")
		}
		return h.assignRepositoryScionIssue(ctx, c, room, actor, issue, in)
	}
	if issue.Kind == "epic" {
		if in.Operation != "close" || !coordinator {
			return nil, errors.New("the coordinator closes the epic after its children are accepted")
		}
		return h.closeScionEpic(ctx, c, room, actor, issue.Number)
	}

	checkpoint := linkedScionCheckpoint(issue, link)
	if in.Operation == "deliver" && in.Outcome != "" && in.Outcome != "branch_only" {
		return nil, errors.New("omit outcome for review or use branch_only for an explicitly unreviewed delivery")
	}
	if (in.Operation == "open_review" || in.Operation == "close") && issue.State == "open" && issue.Lane == "ready" && issue.Claim == nil && checkpoint.Commit == "" && latestScionProgress(issue).Commit != "" && (link.Review == 0 || link.Receipt == "") {
		return nil, fmt.Errorf("issue #%d has file progress but no confirmed delivery. Ask its owner to verify the existing file, claim this issue and deliver with the existing branch and full revision", issue.Number)
	}
	switch in.Operation {
	case "open_review", "review_status", "merge_review":
		review, err := h.repositoryScionReview(ctx, c, room, actor, issue, checkpoint, in)
		if err == nil && in.Operation != "review_status" {
			err = h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, review.Number)
		}
		if err == nil && review.State == "landed" {
			h.scionRooms.leases.Delete(scionKey(room.ID, "issue", issue.Number))
		}
		return review, err
	case "report":
		if !coordinator {
			return nil, errors.New("the room coordinator reports the outcome")
		}
		return h.reportRepositoryScionDelivery(ctx, c, room, actor, issue, in)
	case "close":
		if in.ReviewNumber != 0 || issue.Submission != nil || link.Review > 0 {
			review, err := h.requireLandedScionReview(ctx, c, room, actor, issue, checkpoint, in.ReviewNumber)
			if err != nil {
				return nil, err
			}
			if in.Revision != "" && in.Revision != review.Head {
				return nil, errors.New("inspect the latest review head before closing this issue")
			}
			if review.Head != checkpoint.Commit {
				// Review verification can repair a pre-existing room. Reuse that
				// receipt for the final issue read instead of the stale snapshot.
				room, err = h.scionConversationRoom(room.ID, actor, false)
				if err != nil {
					return nil, err
				}
				checkpoint = linkedScionCheckpoint(issue, room.ScionIssueLinks[issue.Number])
				if checkpoint.Commit != review.Head {
					return nil, errors.New("Scion delivery changed before closing")
				}
			}
		}
		if issue.State == "closed" && issue.Reason == "completed" {
			return issue, nil
		}
		if checkpoint.Commit == "" {
			return nil, fmt.Errorf("Scion has not confirmed delivery of issue #%d", issue.Number)
		}
		if h.im.ScionFlowApprovalPending(room.ScionRepository, issue.Number, checkpoint.Commit) {
			return nil, errors.New("the flow stage is awaiting human approval")
		}
		if err := h.finishScionRoomIssue(ctx, c, room, actor, taskcore.Task{ScionIssue: issue.Number, ScionCommit: checkpoint.Commit}); err != nil {
			return nil, err
		}
		closed, err := scionGet(ctx, c, issue.Number)
		decorateRepositoryProgress(room, &closed)
		return closed, err
	}

	key := scionKey(room.ID, "issue", issue.Number)
	value, _ := h.scionRooms.leases.Load(key)
	held, _ := value.(*conversationLease)
	if held != nil && held.stopUnconfirmed {
		return nil, errors.New("the previous execution has not confirmed its stop. Verify it before continuing")
	}
	if in.Operation == "claim" || in.Operation == "resume" {
		if coordinator {
			return nil, errors.New("the room coordinator delegates execution; mention the Agent who should claim this issue")
		}
		if in.Operation == "resume" {
			s, ok := value.(scionReviewHandle)
			if !ok || s.owner != actor || issue.Submission == nil || issue.Submission.Review != s.Review || checkpoint.Commit != s.Head {
				return nil, errors.New("only the original submitter with a live review handle can resume this version")
			}
			args := s.args()
			args["agent_name"] = h.scionRoomAgentID(actor)
			return h.startRepositoryClaim(ctx, c, room, actor, issue, key, in.SourceID, "issue_claim_resume", args, in)
		}
		if issue.Claim == nil && issue.State == "open" && checkpoint.Commit != "" {
			return nil, fmt.Errorf("issue #%d already has a delivery. Inspect its review before requesting changes", issue.Number)
		}
		if held != nil && held.owner == actor {
			if issue.Claim != nil {
				if in.Target != "" && in.Target != held.target {
					return nil, fmt.Errorf("this claim already pins target %q. Release and reclaim to choose %q", held.target, in.Target)
				}
				if in.Revision != "" {
					if held.workspaceDigest != "" || held.path != "" || held.lease.commit != "" || held.lease.checkpointed {
						return nil, errors.New("a delivery has already started. Finish or release this claim before refreshing its target revision")
					}
					refs, err := scionBranches(ctx, c)
					if err != nil {
						return nil, err
					}
					if refs.tip(held.target) == "" || refs.tip(held.target) != in.Revision {
						return nil, fmt.Errorf("revision does not match the current tip of target %q", held.target)
					}
					if held.review > 0 {
						if refs.tip(held.branch) != held.base {
							return nil, errors.New("review branch moved. Release and reclaim to verify its latest head before delivery")
						}
						if err := verifyScionTargetBase(ctx, c, in.Revision, held.base); err != nil {
							return nil, fmt.Errorf("cannot refresh the review target. Reconcile and retest the source, then release and reclaim: %w", err)
						}
					}
					if err := h.im.RecordScionTarget(room.ID, issue.Number, held.target, in.Revision, held.targetSource, 0, ""); err != nil {
						return nil, err
					}
					held.targetRevision = in.Revision
				} else if refs, err := scionBranches(ctx, c); err != nil {
					return nil, err
				} else if refs.tip(held.target) != held.targetRevision {
					return nil, fmt.Errorf("target %q advanced. Retry claim with revision=%s to refresh the pinned baseline", held.target, refs.tip(held.target))
				}
				if err := c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil); err != nil {
					return nil, err
				}
				if err := h.recordRepositoryClaim(room, issue, held); err != nil {
					return nil, err
				}
				held.touched = time.Now()
				held.sourceID = in.SourceID
				held.describeRepositoryClaim(&issue, room.ScionRepository)
				return issue, h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0)
			}
			h.scionRooms.leases.Delete(key)
		}
		claimed, err := h.claimRepositoryScionIssue(ctx, c, room, actor, issue, key, in)
		if err != nil {
			return nil, err
		}
		return claimed, h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0)
	}
	if held == nil || held.owner != actor || issue.Claim == nil {
		if in.Operation == "deliver" && issue.Claim == nil && checkpoint.Commit != "" {
			decorateRepositoryProgress(room, &issue)
			same, err := h.matchesScionDelivery(ctx, c, room, actor, issue, checkpoint, in)
			if err != nil {
				return nil, err
			}
			if same {
				if issue.Submission != nil && (link.Receipt != scionReceipt(checkpoint) || link.Review != issue.Submission.Review) {
					target := link.TargetBranch
					if target == "" {
						refs, err := scionBranches(ctx, c)
						if err != nil {
							return nil, err
						}
						target = refs.Default
					}
					return h.confirmRepositoryDelivery(ctx, c, room, actor, issue, checkpoint, target)
				}
				if issue.WorkspaceReview == 0 && in.Outcome != "branch_only" && issue.State == "open" && issue.Lane == "ready" {
					return nil, errors.New("this version was delivered as a branch only. Use open_review to request its review")
				}
				return issue, nil
			}
		}
		return nil, errors.New("claim the repository issue before working on it")
	}

	if held.claimPending && in.Operation != "release" {
		return nil, errors.New("Scion claim metadata was not saved. Retry claim before working on this issue")
	}
	held.touched = time.Now()
	held.sourceID = in.SourceID
	args := held.lease.args()
	switch in.Operation {
	case "progress":
		if in.Stage == "" || strings.TrimSpace(in.Progress) == "" {
			return nil, errors.New("stage and progress required")
		}
		args["stage"], args["progress"] = in.Stage, in.Progress
		if err := c.Call(ctx, "issue_claim_heartbeat", args, nil); err != nil {
			return nil, err
		}
		if held.stage != in.Stage {
			held.stage = in.Stage
			held.stageChanges++
			h.scionIssueEvent(room, actor, issue.Number, in.Stage, fmt.Sprintf("%s/%d", held.lease.Run, held.stageChanges), issue.Title, "")
		}
	case "release":
		if err := c.Call(ctx, "issue_claim_release", args, nil); err != nil {
			return nil, err
		}
		h.scionRooms.leases.Delete(key)
		h.scionIssueEvent(room, actor, issue.Number, "released", held.lease.Run, issue.Title, "")
	case "deliver":
		return h.finishRepositoryDelivery(ctx, c, room, actor, issue, held, in)
	default:
		return nil, errors.New("unsupported repository issue operation")
	}
	return scionGet(ctx, c, issue.Number)
}

func (h *Handler) repositoryScionAssignee(ctx context.Context, c scionClient, room apitypes.Room, owner string, current []string) (string, string, error) {
	member := h.resolveCSGClawParticipantUserID(strings.TrimSpace(owner))
	if !h.im.IsScionAgentMember(room.ID, member) {
		return "", "", errors.New("provide the owner_id of an active Agent in this room. For a human colleague, resolve the Scion account with room_scion_people and use native issue_update through room_scion_call")
	}
	if h.participantBridgeTargetForRoomMember(member).matches(room.CoordinatorID) {
		return "", "", errors.New("the coordinator delegates execution; choose another room Agent")
	}
	agentID := h.scionRoomAgentID(member)
	if agentID == "" {
		return "", "", errors.New("Scion assignee identity is unavailable")
	}
	if _, delegated := c.(scionAgentSession); !delegated {
		return member, agentID, nil
	}
	h.scionCredentialMu.Lock()
	identities, err := h.ensureScionRoomIdentities(ctx, room.ScionRepository, []string{agentID})
	h.scionCredentialMu.Unlock()
	if err != nil {
		return "", "", err
	}
	identity := identities[agentID]
	if identity.Subject == "" {
		return "", "", errors.New("Scion assignee identity is unavailable")
	}
	// Creating a delegated identity in Core doesn't create a Hub profile.
	// Hub requires one for new assignees. Sign in with a bounded read as the
	// target, keeping all issue mutations on the coordinator's session.
	if !slices.Contains(current, identity.Subject) {
		target, err := h.openScionAgentSession(ctx, room.ScionRepository, identity)
		if err != nil {
			return "", "", fmt.Errorf("connect the Scion assignee: %w", err)
		}
		defer target.Close()
		if err := target.Call(ctx, "issue_list", map[string]any{"limit": 1}, nil); err != nil {
			return "", "", fmt.Errorf("check the assignee's Scion Hub access: %w", err)
		}
	}
	return member, identity.Subject, nil
}

func (h *Handler) assignRepositoryScionIssue(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, in scionWorkInput) (scionIssue, error) {
	if issue.State != "open" || issue.Kind == "epic" {
		return issue, errors.New("only open execution issues can be assigned")
	}
	member, subject, err := h.repositoryScionAssignee(ctx, c, room, in.OwnerID, issue.Assignees)
	if err != nil {
		return issue, err
	}
	// The assignee may already be the new worker while the old claim still
	// belongs to someone else. A local turn may also outlive its remote claim.
	key := scionKey(room.ID, "issue", issue.Number)
	value, _ := h.scionRooms.leases.Load(key)
	held, _ := value.(*conversationLease)
	transfer := issue.Claim != nil && issue.Claim.Agent != h.scionRoomAgentID(member)
	if held != nil && !held.lease.finished && !h.participantBridgeTargetForRoomMember(held.owner).matches(member) {
		transfer = true
	}
	link := room.ScionIssueLinks[issue.Number]
	replay := in.SourceID != "" && link.RestartSourceID == in.SourceID
	handoff := in.Restart || transfer || replay
	if handoff {
		if in.SourceID == "" {
			return issue, errors.New("reassignment requires a current coordinator turn")
		}
		if h.im.ScionIssueTopic(room.ID, issue.Number) == "" {
			if _, err := h.im.ScionWorkTopic(room.ID, in.SourceID); err != nil {
				return issue, err
			}
		}
		issue, err = h.restartScionWork(ctx, c, room, issue, in.SourceID)
		if err != nil {
			return issue, err
		}
	}
	assignees := []string{subject}
	if !slices.Equal(issue.Assignees, assignees) {
		if err := c.Call(ctx, "issue_update", map[string]any{"number": issue.Number, "assignees": assignees}, nil); err != nil {
			return issue, err
		}
		updated, err := scionGet(ctx, c, issue.Number)
		if err != nil {
			return issue, err
		}
		if updated.State != "open" || !slices.Equal(updated.Assignees, assignees) {
			return issue, fmt.Errorf("Scion did not confirm the requested assignee for issue #%d; inspect the issue before handing it off", issue.Number)
		}
		issue = updated
	}
	if handoff && issue.Claim != nil {
		return issue, fmt.Errorf("issue #%d was claimed during reassignment. Check its current owner before handing off", issue.Number)
	}
	if err := h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0); err != nil {
		return issue, err
	}
	if handoff {
		return issue, h.notifyScionReassignment(ctx, room, actor, member, issue, in)
	}
	if link.StopSourceID != "" {
		h.scionIssueEvent(room, actor, issue.Number, "assigned", in.SourceID, issue.Title, member)
	}
	return issue, nil
}

// A transfer and an explicit same-worker restart share the same stop barrier.
func (h *Handler) restartScionWork(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, source string) (scionIssue, error) {
	link := room.ScionIssueLinks[issue.Number]
	if link.RestartSourceID == source && issue.Claim != nil {
		return issue, errors.New("this restart was already requested. Check the current claim before continuing")
	}
	return h.stopAndReleaseScionWork(ctx, c, room, issue, source, nil)
}

// The original claimant must release its own fenced lease. An empty restart
// source means a user stop, for which the old messages are already retired.
func (h *Handler) stopAndReleaseScionWork(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, restartSource string, targets []int) (scionIssue, error) {
	key := scionKey(room.ID, "issue", issue.Number)
	value, _ := h.scionRooms.leases.Load(key)
	held, ok := value.(*conversationLease)
	if !ok && issue.Claim == nil {
		return issue, nil
	}
	if !ok || held.lease.finished || held.sourceID == "" || issue.Claim != nil && issue.Claim.Agent != h.scionRoomAgentID(held.owner) {
		return issue, errors.New("the active claim cannot be matched to this room. Verify its owner before releasing it")
	}
	// A claim may have expired while the local turn is still writing.
	if held.stopUnconfirmed || !h.stopScionTurn(ctx, room, held, targets) {
		held.stopUnconfirmed = true
		return issue, errors.New("the previous turn has not confirmed its stop. Verify its execution before releasing its claim")
	}
	if restartSource != "" {
		if err := h.im.RetireScionExecution(room.ID, issue.Number, held.owner, restartSource); err != nil {
			return issue, err
		}
	}
	// Release with the original claimant's credentials and exact lease. A
	// lost reply is reconciled by reading the issue, never by releasing again.
	var releaseErr error
	if issue.Claim != nil {
		worker, err := h.connectScionAsAgent(ctx, room, held.owner)
		if err != nil {
			return issue, err
		}
		defer worker.Close()
		releaseErr = worker.Call(ctx, "issue_claim_release", held.lease.args(), nil)
	}
	updated, err := scionGet(ctx, c, issue.Number)
	if err != nil || updated.Claim != nil || updated.State != "open" || restartSource != "" && updated.Lane != "ready" {
		if releaseErr != nil {
			return issue, releaseErr
		}
		return issue, errors.New("could not confirm the issue state after release. Check its current state")
	}
	h.scionRooms.leases.Delete(key)
	if restartSource != "" {
		h.scionIssueEvent(room, held.owner, issue.Number, "released", held.lease.Run, issue.Title, "")
	}
	return updated, nil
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
	subject := agentID
	if session, ok := c.(scionAgentSession); ok {
		subject = session.identity.Subject
	}
	// An explicit assignment reserves the work. Otherwise Scion arbitrates
	// concurrent claims without writing an assignee on the issue.
	if len(issue.Assignees) > 0 && !slices.Contains(issue.Assignees, subject) {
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
		} else if in.ConfirmNoReview && checkpoint.Commit == refs.tip(pending.Branch) {
			checkpointMatches = true
		}
		if link.TargetBranch != target || checkpoint.Branch != pending.Branch || !checkpointMatches ||
			link.Review != 0 && link.Review != review.Number || issue.Submission != nil {
			return "", errors.New("the pending review no longer matches the issue checkpoint or target")
		}
		branch = pending.Branch
		switch {
		case in.ConfirmNoReview:
			head = refs.tip(branch)
		case in.ReviewNumber == 0 || review.Head == pending.ExpectedHead:
			head = pending.Head
		}
	}
	awaitingPush := scionRevision.MatchString(pending.ExpectedHead) && review.Head == pending.ExpectedHead
	if review.Number > 0 && (review.State != "open" || !review.sameRepository(room.ScionRepository) || review.Target != target ||
		review.SourceBranch != branch || review.Head != head && !awaitingPush) {
		return "", errors.New("the existing review repository, branch or head does not match. Inspect the review before claiming")
	}
	if refs.tip(target) != revision || branch == "" || branch == target || refs.tip(branch) != head {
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
			if review.Target == "" || refs.tip(review.Target) == "" {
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
	if target == "" || refs.tip(target) == "" {
		return "", "", "", errors.New("the selected target branch does not exist or cannot be read")
	}
	return target, refs.tip(target), source, nil
}

// A review or downstream deliverable is valid only for the prerequisite
// revisions seen at claim time. Non-file prerequisites can have no commit.
func repositoryInputVersions(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue) (map[int]string, error) {
	inputs := make(map[int]string)
	for _, r := range issue.Relations {
		if r.Kind != "blocked_by" {
			continue
		}
		source, err := scionGet(ctx, c, r.Number)
		if err != nil {
			return nil, err
		}
		if source.Number != r.Number || source.State != "closed" || source.Reason != "completed" || source.Claim != nil {
			return nil, fmt.Errorf("prerequisite #%d is not completed", r.Number)
		}
		link := room.ScionIssueLinks[r.Number]
		revision := linkedScionCheckpoint(source, link).Commit
		if revision == "" && (link.Receipt != "" || link.Review > 0 || len(source.Paths) > 0) {
			return nil, fmt.Errorf("prerequisite #%d has no confirmed file revision", r.Number)
		}
		inputs[r.Number] = revision
	}
	return inputs, nil
}

// When retrying a checkpoint, verify local inputs against the published
// commit. Never create a second commit just to retry a review request.
func (h *Handler) matchesScionDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (bool, error) {
	if len(in.WorkspaceFiles) != 0 {
		if checkpoint.Agent != h.scionRoomAgentID(actor) {
			return false, errors.New("only the submitter can retry a workspace_files delivery")
		}
		files, err := readScionWorkspaceFiles(room, issue, in)
		if err != nil {
			return false, err
		}
		defer files.close()
		if err := verifyScionPublication(ctx, c, checkpoint.Commit, in.Revision, checkpoint.Branch, scionWorkspaceTrailer(files.digest)); err != nil {
			return false, err
		}
		if err := verifyScionWorkspaceFiles(ctx, c, checkpoint.Commit, files); err != nil {
			return false, err
		}
		return true, nil
	}
	if in.Content != "" {
		path, err := repositoryScionDeliveryPath(issue, in.Path)
		if err != nil {
			return false, err
		}
		actual, err := scionRead(ctx, c, checkpoint.Commit, path)
		return actual == in.Content, err
	}
	return in.Revision == checkpoint.Commit && in.Branch == checkpoint.Branch, nil
}

func (h *Handler) deliverRepositoryScionIssue(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, in scionWorkInput) (string, error) {
	inputs, err := repositoryInputVersions(ctx, c, room, issue)
	if err != nil {
		return "", err
	}
	if !maps.Equal(held.inputs, inputs) {
		return "", errors.New("prerequisite versions changed; release, reclaim and review the latest revisions before delivery")
	}
	lease := &held.lease
	if pending := room.ScionIssueLinks[issue.Number].PendingReview; pending.Head != "" && held.path == "" && held.workspaceDigest == "" {
		checkpoint := latestScionProgress(issue)
		if pending.CheckpointCandidate != "" && matchesScionPendingCheckpoint(checkpoint, pending) && checkpoint.Commit != pending.Head {
			// The previous checkpoint is still live. Retry only the pinned candidate.
			checkpoint.Commit = pending.Head
		}
		if checkpoint.Branch != pending.Branch || checkpoint.Commit != pending.Head || held.branch != pending.Branch {
			return "", errors.New("the pending review checkpoint changed after reclaim")
		}
		if held.createChecked && lease.commit != pending.Head {
			// The old checkpoint remains durable until the successor has a
			// checkpoint of its own. Only accept the exact tip tested at claim.
			if in.Branch != held.branch || in.Revision != lease.commit || in.Content != "" || len(in.WorkspaceFiles) != 0 {
				return "", errors.New("deliver the reconciled source_branch and source_revision returned by claim")
			}
			checkpoint.Commit = lease.commit
		} else if lease.commit != pending.Head {
			return "", errors.New("the pending publication changed after reclaim")
		}
		// A fresh claim returns the published tip. The workspace trailer must
		// still be checked against the parent used for the original commit.
		if len(in.WorkspaceFiles) != 0 && in.Revision == pending.Head {
			// Older links used the previous review head or the claim target.
			in.Revision = cmp.Or(pending.WorkspaceBase, pending.ExpectedHead, room.ScionIssueLinks[issue.Number].TargetRevision)
		}
		same, err := h.matchesScionDelivery(ctx, c, room, held.owner, issue, checkpoint, in)
		if err != nil {
			return "", err
		}
		if !same {
			return "", errors.New("retry the pending review with the source_branch and source_revision returned by claim")
		}
		in.Content, in.WorkspaceFiles = "", nil
		in.Branch, in.Revision = checkpoint.Branch, checkpoint.Commit
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return "", err
	}
	target := held.target
	if in.Target != "" {
		if target != "" && target != in.Target {
			return "", errors.New("retry this delivery with its original target branch")
		}
		target = in.Target
	}
	if target == "" {
		target = room.ScionIssueLinks[issue.Number].TargetBranch
	}
	if target == "" {
		target = refs.Default
	}
	if target == "" || refs.tip(target) == "" {
		return "", errors.New("the selected target branch does not exist or cannot be read")
	}
	if in.Branch == target {
		return "", errors.New("the delivery source must be a different branch from the review target")
	}
	pendingReview := false
	if held.review > 0 {
		candidate := lease.commit
		if in.Content == "" && len(in.WorkspaceFiles) == 0 {
			if in.Branch != held.branch || in.Revision != refs.tip(held.branch) {
				return "", errors.New("resumed delivery must use the current head of its existing review branch")
			}
			candidate = in.Revision
		}
		review, err := readScionDeliveryReview(ctx, c, room.ScionRepository, held, candidate)
		if err != nil {
			return "", err
		}
		pendingReview = held.submitting && review.Head == lease.commit && refs.tip(held.branch) == lease.commit
	}
	if held.targetRevision == "" {
		held.targetRevision = refs.tip(target)
	} else if refs.tip(target) != held.targetRevision && !pendingReview {
		return "", fmt.Errorf("target branch %q advanced since claim. Reconcile and retest before refreshing the pinned revision", target)
	}
	held.target = target
	if len(in.WorkspaceFiles) != 0 {
		if err := h.publishScionWorkspaceFiles(ctx, c, room, issue, held, refs, in); err != nil {
			return "", err
		}
		in.Branch, in.Revision = held.branch, lease.commit
		refs, err = scionBranches(ctx, c)
		if err != nil {
			return "", err
		}
		if refs.tip(held.target) != held.targetRevision && !pendingReview {
			return "", fmt.Errorf("target branch %q advanced during delivery. Reconcile its latest revision and retest before retrying", held.target)
		}
	} else if held.workspaceDigest != "" && !lease.checkpointed {
		return "", errors.New("retry with the original workspace_files and base revision to verify the publication")
	}
	if in.Content == "" {
		if held.path != "" || in.Branch == "" || !scionRevision.MatchString(in.Revision) || refs.tip(in.Branch) != in.Revision {
			return "", errors.New("provide the verified branch and its current commit for this delivery")
		}
		if !pendingReview {
			if err := verifyScionTargetBase(ctx, c, refs.tip(held.target), in.Revision); err != nil {
				return "", err
			}
		}
		if lease.commit != "" && (lease.commit != in.Revision || held.branch != in.Branch) {
			return "", errors.New("retry this delivery with its original commit")
		}
		lease.commit, held.branch = in.Revision, in.Branch
		progress := cmp.Or(strings.TrimSpace(in.Progress), "Delivery ready for review")
		if err := h.checkpointRepositoryDelivery(ctx, c, room, issue, held, "review", progress); err != nil {
			return "", err
		}
		return lease.commit, nil
	}
	if strings.TrimSpace(in.Content) == "" || in.Branch != "" || in.Revision != "" {
		return "", errors.New("provide text content or a verified branch and commit")
	}
	path, err := repositoryScionDeliveryPath(issue, in.Path)
	if err != nil {
		return "", err
	}
	if held.path != "" && held.path != path || held.path == "" && lease.commit != "" {
		return "", errors.New("retry this delivery with its original file")
	}
	publicationScope := room.ScionRepository + "/" + lease.Run
	item := apitypes.ScionWorkItem{Number: issue.Number, Path: path, Base: held.base}
	if item.Base == "" {
		item.Base = held.targetRevision
	}
	key := scionPublicationKey(publicationScope, item)
	item.Branch = "task/" + key[:28]
	if held.review > 0 && held.branch != "" {
		item.Branch = held.branch
	}
	if lease.content != "" && lease.content != in.Content {
		return "", errors.New("retry this delivery with the original file content")
	}
	if lease.commit == "" && lease.content != "" {
		item.PublicationDigest = scionContentDigest(in.Content)
		if held.review > 0 {
			// The review pins the source branch, which need not be a managed task branch.
			lease.commit, _, err = recoverScionPublicationTip(ctx, c, publicationScope, item, refs.tip(held.branch))
		} else {
			lease.commit, _, err = recoverScionPublication(ctx, c, publicationScope, item)
		}
		if err != nil {
			return "", err
		}
	}
	task := taskcore.Task{ScionIssue: issue.Number, ScionPath: path, ScionBase: item.Base, ScionBranch: item.Branch, ScionCommit: lease.commit}
	if held.review > 0 {
		if err := verifyResumedScionBranch(refs, item.Branch, held.target, held.base, lease.commit); err != nil {
			return "", err
		}
	} else if err := ensureScionBranch(ctx, c, task); err != nil {
		return "", err
	}
	held.branch, held.base, held.path = item.Branch, item.Base, path
	if err := c.Call(ctx, "issue_claim_heartbeat", lease.args(), nil); err != nil {
		return "", err
	}
	if lease.commit == "" {
		if err := verifyScionCommitBase(ctx, c, held); err != nil {
			return "", err
		}
	}
	if err := writeScionFile(ctx, c, lease, task, key, in.Content, held.base); err != nil {
		return "", err
	}
	if !lease.checkpointed {
		if err := verifyScionPublicationRefs(ctx, c, held); err != nil {
			return "", err
		}
		if err := h.checkpointRepositoryDelivery(ctx, c, room, issue, held, "impl", scionDeliveryProgress(path)); err != nil {
			return "", err
		}
	}
	return lease.commit, nil
}

// Re-read both refs after the lease heartbeat, immediately before a local write.
func verifyScionCommitBase(ctx context.Context, c scionClient, held *conversationLease) error {
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return err
	}
	if refs.tip(held.target) != held.targetRevision {
		return fmt.Errorf("target branch %q advanced before publication. Reconcile its latest revision and retest", held.target)
	}
	return verifyResumedScionBranch(refs, held.branch, held.target, held.base, "")
}

func verifyResumedScionBranch(refs scionRefs, branch, target, base, commit string) error {
	if refs.Default == "" || branch == refs.Default {
		return errors.New("local publication requires a non-default review branch. Deliver the verified published branch and revision instead")
	}
	tip := refs.tip(branch)
	if branch == "" || branch == target || tip == "" || tip != base && (commit == "" || tip != commit) {
		return fmt.Errorf("resumed review branch %q changed or points at its target. Inspect the live review and branch before publishing", branch)
	}
	return nil
}

func repositoryScionDeliveryPath(issue scionIssue, path string) (string, error) {
	path = strings.TrimSpace(path)
	// Older issues can supply a default for single-file deliveries. Scion
	// scope_paths describe scheduling overlap, not a delivery allowlist.
	if path == "" && len(issue.Paths) == 1 {
		path = issue.Paths[0]
	}
	if path == "" || path != ".gitignore" && checkScionPlan([]roomtask.PlanItem{{ScionPath: path}}, "") != nil {
		return "", errors.New("choose a visible repository-relative file path")
	}
	return path, nil
}

func repositoryScionCheckpoint(issue scionIssue) scionProgress {
	if !scionDeliveryConfirmed(issue) {
		return scionProgress{}
	}
	return latestScionProgress(issue)
}

func latestScionProgress(issue scionIssue) scionProgress {
	var checkpoint scionProgress
	for _, progress := range issue.Progress {
		if scionRevision.MatchString(progress.Commit) && progress.Branch != "" && (checkpoint.Commit == "" || progress.Created > checkpoint.Created) {
			checkpoint = progress
		}
	}
	return checkpoint
}

func (h *Handler) requireLandedScionReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, number int) (scionDeliveryReview, error) {
	review, err := h.repositoryScionReview(ctx, c, room, actor, issue, checkpoint, scionWorkInput{Operation: "review_status", ReviewNumber: number})
	if err == nil && review.State != "landed" {
		err = fmt.Errorf("issue #%d review is %s: %s", issue.Number, review.State, review.URL)
	}
	return review, err
}

func (h *Handler) reportRepositoryScionDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, in scionWorkInput) (any, error) {
	// Include topic references from rooms created before repository-native work.
	links := make(map[int]apitypes.ScionIssueLink, len(room.ScionIssueLinks))
	maps.Copy(links, room.ScionIssueLinks)
	for n, link := range links {
		if topic := h.im.ScionIssueTopic(room.ID, n); topic != "" && link.ThreadRootID != topic {
			link.ThreadRootID = topic
			links[n] = link
		}
	}
	for _, item := range room.ScionWork {
		if item.Kind == "epic" {
			continue
		}
		link := links[item.Number]
		if item.ThreadRootID != "" {
			link.ThreadRootID = item.ThreadRootID
		}
		if link.Review == 0 {
			link.Review = item.Review
		}
		links[item.Number] = link
	}
	topic := links[issue.Number].ThreadRootID
	if topic == "" {
		var err error
		topic, err = h.im.ScionWorkTopic(room.ID, in.SourceID)
		if err != nil {
			return nil, err
		}
	}
	switch in.Outcome {
	case "", "merged":
		numbers := []int{issue.Number}
		for n, link := range links {
			if n != issue.Number && topic != "" && link.ThreadRootID == topic {
				numbers = append(numbers, n)
			}
		}
		slices.Sort(numbers[1:])
		for _, n := range numbers {
			current := issue
			if n != issue.Number {
				var err error
				current, err = scionGet(ctx, c, n)
				if err != nil {
					return nil, fmt.Errorf("verify issue #%d: %w", n, err)
				}
			}
			// An explicit review number only identifies the selected issue.
			review := links[n].Review
			if current.Submission != nil && current.Submission.Review > 0 {
				review = current.Submission.Review
			}
			if n == issue.Number && in.ReviewNumber != 0 {
				review = in.ReviewNumber
			}
			if _, err := h.requireLandedScionReview(ctx, c, room, actor, current, linkedScionCheckpoint(current, links[n]), review); err != nil {
				return nil, fmt.Errorf("verify issue #%d: %w", n, err)
			}
		}
	case "branch_only":
		if linkedScionCheckpoint(issue, links[issue.Number]).Commit == "" {
			return nil, errors.New("confirm the delivered revision before reporting a branch result")
		}
	case "needs_attention":
	default:
		return nil, errors.New("invalid report outcome")
	}
	return h.im.ReportScionResult(room.ID, actor, topic, in.SourceID, in.Outcome == "needs_attention", in.Body)
}

func lookupRepositoryReview(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	link := room.ScionIssueLinks[issue.Number]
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
	if refs.tip(target) == "" {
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
		!review.sameRepository(room.ScionRepository) {
		return review, errors.New("the review does not match this issue's delivery and target")
	}
	if review.Head != checkpoint.Commit {
		if err := verifyScionReviewUpdate(ctx, c, room, issue, review, refs, target); err != nil {
			return review, err
		}
	}
	review.URL = fmt.Sprintf("%s/%s/reviews/%d", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), review.Number)
	return review, nil
}

func (h *Handler) repositoryScionReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (scionDeliveryReview, error) {
	review, err := lookupRepositoryReview(ctx, c, room, issue, checkpoint, in)
	if err != nil {
		return review, err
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
	if err := verifyScionTargetBase(ctx, c, refs.tip(review.Target), review.Head); err != nil {
		return review, err
	}
	if _, delegated := c.(scionAgentSession); delegated {
		if err := h.upgradeLegacyScionGrant(ctx, room, actor); err != nil {
			return review, err
		}
	}
	var result struct{ Queued bool }
	if err := c.Call(ctx, "review_land", map[string]any{
		"number": review.Number, "expected_head": review.Head, "delete_branch": false,
		"request_id": "land-" + scionKey(room.ScionRepository, review.Head, review.Number),
	}, &result); err != nil {
		return review, err
	}
	next, err := h.repositoryScionReview(ctx, c, room, actor, issue, checkpoint, scionWorkInput{Operation: "review_status", ReviewNumber: review.Number})
	next.Queued = result.Queued && next.State != "landed"
	return next, err
}
