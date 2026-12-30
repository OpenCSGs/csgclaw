package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/taskcore"
)

func usesRepositoryScionIssues(room apitypes.Room) bool {
	return room.IsScion() && room.ScionRepository != "" && room.Flow == nil
}

// Keep the live lease and topic references locally. Scion owns assignment,
// progress, checkpoints, review status and dependency state.
func (h *Handler) repositoryScionWork(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput) (any, error) {
	if in.Number <= 0 {
		return nil, errors.New("provide a repository issue number")
	}
	if in.Operation == "submit" {
		if !scionRevision.MatchString(in.Revision) || in.Branch == "" || in.Outcome != "" || len(in.WorkspaceFiles) > 0 || in.Content != "" {
			return nil, errors.New("submit requires a published branch and full revision")
		}
		in.Operation = "deliver"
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
	if link.StopSourceID != "" && (in.Operation == "merge_review" || in.Operation == "close" || in.Operation == "open_review") {
		return nil, errors.New("the user stopped this work. Wait for a new assignment")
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
	case "confirm_revision":
		if !coordinator || in.ReviewNumber <= 0 || in.ReviewRevision <= 0 || strings.TrimSpace(in.Body) == "" || link.StopSourceID != "" {
			return nil, errors.New("the coordinator must provide the review, revision number, full head and verification evidence")
		}
		review, err := lookupRepositoryReview(ctx, c, room, issue, checkpoint, in)
		if err != nil {
			return nil, err
		}
		if review.Number != link.Review || review.Head != in.Revision || review.Revision != in.ReviewRevision || link.Receipt == "" {
			return nil, errors.New("review changed. Verify the current revision before confirming")
		}
		if !review.RequiresVerification {
			return review, nil
		}
		in.CommentKind = "accepted"
		in.Body = fmt.Sprintf("Verified review #%d r%d (%s)\n\n%s", review.Number, review.Revision, review.Head, in.Body)
		if _, err := h.commentScionIssue(ctx, c, room, actor, in); err != nil {
			return nil, err
		}
		latest, err := lookupRepositoryReview(ctx, c, room, issue, checkpoint, in)
		if err != nil {
			return nil, err
		}
		if latest.Head != review.Head || latest.Number != review.Number || latest.Revision != review.Revision {
			return nil, errors.New("review changed while saving verification. Recheck the current revision")
		}
		if err := h.im.ConfirmScionRevision(room.ID, issue.Number, link, review.Head, review.Revision); err != nil {
			return nil, err
		}
		review.RequiresVerification = false
		return review, nil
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
			if in.Revision != "" && in.Revision != review.Head || in.ReviewRevision > 0 && in.ReviewRevision != review.Revision {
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
			issue.FollowUps = h.notifyScionSuccessors(ctx, c, room, actor, issue)
			return issue, nil
		}
		if checkpoint.Commit == "" {
			return nil, fmt.Errorf("Scion has not confirmed delivery of issue #%d", issue.Number)
		}
		if in.Revision != "" && in.Revision != checkpoint.Commit {
			return nil, fmt.Errorf("Scion delivery for issue #%d changed. Verify the current revision before closing", issue.Number)
		}
		if h.im.ScionFlowApprovalPending(room.ScionRepository, issue.Number, checkpoint.Commit) {
			return nil, errors.New("the flow stage is awaiting human approval")
		}
		if err := h.finishScionRoomIssue(ctx, c, room, actor, taskcore.Task{ScionIssue: issue.Number, ScionCommit: checkpoint.Commit}); err != nil {
			return nil, err
		}
		closed, err := scionGet(ctx, c, issue.Number)
		if err == nil {
			decorateRepositoryProgress(room, &closed)
			closed.FollowUps = h.notifyScionSuccessors(ctx, c, room, actor, closed)
		}
		return closed, err
	}

	key := scionKey(room.ID, "issue", issue.Number)
	value, _ := h.scionRooms.leases.Load(key)
	held, _ := value.(*conversationLease)
	if held != nil && issue.Claim != nil && h.scionClaimChanged(room, held, issue) {
		return nil, scionClaimError(issue, held, actor)
	}
	if held != nil && (held.stopUnconfirmed || held.turnStopped || held.lease.finished) {
		return nil, errors.New("the previous execution has not confirmed its stop. Verify it before continuing")
	}
	if in.Operation == "claim" || in.Operation == "resume" {
		if coordinator && !explicitScionAssignee(c, h.scionRoomAgentID(actor), issue.Assignees) {
			return nil, errors.New("the room coordinator delegates execution unless explicitly assigned this issue")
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
					if refs.Tip(held.target) == "" || refs.Tip(held.target) != in.Revision {
						return nil, fmt.Errorf("revision does not match the current tip of target %q", held.target)
					}
					if held.review > 0 {
						if refs.Tip(held.branch) != held.base {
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
				} else if refs.Tip(held.target) != held.targetRevision {
					return nil, fmt.Errorf("target %q advanced. Retry claim with revision=%s to refresh the pinned baseline", held.target, refs.Tip(held.target))
				}
				if err := c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil); err != nil {
					return nil, err
				}
				if err := h.recordRepositoryClaim(room, issue, held); err != nil {
					return nil, err
				}
				held.touched = time.Now()
				if in.SourceID != "" {
					held.sourceID = in.SourceID
				}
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
				if issue.State == "open" && link.Receipt == scionReceipt(checkpoint) && checkpoint.Agent == h.scionRoomAgentID(actor) {
					h.notifyScionDelivery(room, actor, &issue, checkpoint)
				}
				return issue, nil
			}
		}
		return nil, scionClaimError(issue, held, actor)
	}

	if held.renewalPending && in.Operation != "release" {
		if err := c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil); err != nil {
			return nil, fmt.Errorf("renewal unconfirmed for #%d held by %q. Preserve changes and retry after checking connectivity: %w", issue.Number, issue.Claim.Agent, err)
		}
		held.renewalPending = false
	}
	if held.claimPending && in.Operation != "release" {
		return nil, errors.New("Scion claim metadata was not saved. Retry claim before working on this issue")
	}
	held.touched = time.Now()
	if in.SourceID != "" {
		held.sourceID = in.SourceID
	}
	args := held.lease.args()
	switch in.Operation {
	case "prepare", "status", "diff", "commit", "sync", "publish":
		return h.scionCheckout(ctx, c, room, actor, in, held)
	case "checkpoint":
		return h.checkpointScionVersion(ctx, c, room, issue, held, in)
	case "publish_review":
		if in.Title != "" || in.Body != "" {
			return nil, errors.New("use native review_create for an independent draft or custom proposal")
		}
		if _, err := h.deliverRepositoryScionIssue(ctx, c, room, issue, held, in); err != nil {
			return nil, err
		}
		review, err := h.publishRepositoryReview(ctx, c, room, issue, held, in)
		if err == nil {
			// This version can be tested before the author formally submits it.
			held.base = review.Head
			held.lease.commit, held.lease.checkpointed = "", false
		}
		return review, err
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
