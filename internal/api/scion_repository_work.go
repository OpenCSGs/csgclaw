package api

import (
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
	coordinator := h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID)
	if in.Operation == "assign" {
		if !coordinator {
			return nil, errors.New("only the room coordinator can assign a repository issue")
		}
		assigned, err := h.assignRepositoryScionIssue(ctx, c, room, issue, in.OwnerID)
		if err != nil {
			return nil, err
		}
		return assigned, h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0)
	}
	if issue.Kind == "epic" {
		if in.Operation != "close" || !coordinator {
			return nil, errors.New("the coordinator closes the epic after its children are accepted")
		}
		return h.closeScionEpic(ctx, c, room, actor, issue.Number)
	}

	checkpoint := repositoryScionCheckpoint(issue)
	switch in.Operation {
	case "open_review", "review_status", "merge_review":
		review, err := h.repositoryScionReview(ctx, c, room, actor, issue, checkpoint, in)
		if err == nil && in.Operation != "review_status" {
			err = h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, review.Number)
		}
		return review, err
	case "report":
		if !coordinator {
			return nil, errors.New("the room coordinator reports the outcome")
		}
		return h.reportRepositoryScionDelivery(ctx, c, room, actor, issue, in)
	case "close":
		if in.ReviewNumber != 0 || issue.Submission != nil && issue.Submission.Review != 0 {
			if _, err := h.requireLandedScionReview(ctx, c, room, actor, issue, checkpoint, in.ReviewNumber); err != nil {
				return nil, err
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
		return scionGet(ctx, c, issue.Number)
	}

	key := scionKey(room.ID, "issue", issue.Number)
	value, _ := h.scionRooms.leases.Load(key)
	held, _ := value.(*conversationLease)
	if in.Operation == "claim" {
		if coordinator {
			return nil, errors.New("the room coordinator delegates execution; mention the Agent who should claim this issue")
		}
		if held != nil && held.owner == actor {
			if issue.Claim != nil {
				if err := c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil); err != nil {
					return nil, err
				}
				held.touched = time.Now()
				return issue, h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0)
			}
			h.scionRooms.leases.Delete(key)
		}
		claimed, err := h.claimRepositoryScionIssue(ctx, c, room, actor, issue, key)
		if err != nil {
			return nil, err
		}
		return claimed, h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0)
	}
	if held == nil || held.owner != actor {
		if held == nil && in.Operation == "deliver" && issue.Claim == nil && checkpoint.Commit != "" {
			if in.Content == "" && in.Revision == checkpoint.Commit && in.Branch == checkpoint.Branch {
				return issue, nil
			}
			if in.Content != "" {
				path, err := repositoryScionDeliveryPath(issue, in.Path)
				if err != nil {
					return nil, err
				}
				actual, err := scionRead(ctx, c, checkpoint.Commit, path)
				if err != nil {
					return nil, err
				}
				if actual == in.Content {
					return issue, nil
				}
			}
		}
		return nil, errors.New("claim the repository issue before working on it")
	}

	held.touched = time.Now()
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
		commit, err := h.deliverRepositoryScionIssue(ctx, c, room.ScionRepository, issue, held, in)
		if err != nil {
			return nil, err
		}
		h.scionRooms.leases.Delete(key)
		h.scionIssueEvent(room, actor, issue.Number, "delivered", commit, issue.Title, "")
	default:
		return nil, errors.New("unsupported repository issue operation")
	}
	return scionGet(ctx, c, issue.Number)
}

func (h *Handler) repositoryScionAssignee(ctx context.Context, c scionClient, room apitypes.Room, owner string, current []string) (string, string, error) {
	member := h.resolveCSGClawParticipantUserID(strings.TrimSpace(owner))
	if !h.im.IsScionAgentMember(room.ID, member) {
		return "", "", errors.New("provide the owner_id of an active Agent in this room")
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

func (h *Handler) assignRepositoryScionIssue(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, owner string) (scionIssue, error) {
	if issue.State != "open" || issue.Kind == "epic" {
		return issue, errors.New("only open execution issues can be assigned")
	}
	_, subject, err := h.repositoryScionAssignee(ctx, c, room, owner, issue.Assignees)
	if err != nil {
		return issue, err
	}
	assignees := []string{subject}
	if slices.Equal(issue.Assignees, assignees) {
		return issue, nil
	}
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
	return updated, nil
}

func (h *Handler) claimRepositoryScionIssue(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, key string) (scionIssue, error) {
	if issue.Claim != nil {
		return issue, fmt.Errorf("issue #%d already has an active claim. Wait for release or expiry before claiming it", issue.Number)
	}
	if issue.State != "open" || issue.Lane != "ready" {
		return issue, errors.New("issue is not ready for a claim")
	}
	agentID := h.scionRoomAgentID(actor)
	subject := agentID
	if session, ok := c.(scionAgentSession); ok {
		subject = session.subject
	}
	// An explicit assignment reserves the work. Otherwise Scion arbitrates
	// concurrent claims without writing an assignee on the issue.
	if len(issue.Assignees) > 0 && !slices.Contains(issue.Assignees, subject) {
		return issue, fmt.Errorf("issue #%d is assigned to another Scion identity. Ask the coordinator to check the assignment", issue.Number)
	}
	inputs, err := repositoryInputVersions(ctx, c, issue)
	if err != nil {
		return issue, err
	}
	var response struct{ Claim scionLease }
	if err := c.Call(ctx, "issue_claim", map[string]any{"number": issue.Number, "agent_name": agentID}, &response); err != nil {
		return issue, err
	}
	lease := response.Claim
	if lease.Number != issue.Number || lease.Run == "" || lease.Fence <= 0 {
		return issue, errors.New("invalid Scion claim")
	}
	held := &conversationLease{owner: actor, lease: lease, touched: time.Now(), inputs: inputs}
	h.scionRooms.leases.Store(key, held)
	h.scionIssueEvent(room, actor, issue.Number, "claimed", lease.Run, issue.Title, "")
	go h.renewConversationLease(room, key, held)
	return scionGet(ctx, c, issue.Number)
}

// A review or downstream deliverable is valid only for the prerequisite
// revisions seen at claim time. Non-file prerequisites can have no commit.
func repositoryInputVersions(ctx context.Context, c scionClient, issue scionIssue) (map[int]string, error) {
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
		revision := repositoryScionCheckpoint(source).Commit
		if len(source.Paths) > 0 && revision == "" {
			return nil, fmt.Errorf("prerequisite #%d has no confirmed file revision", r.Number)
		}
		inputs[r.Number] = revision
	}
	return inputs, nil
}

func (h *Handler) deliverRepositoryScionIssue(ctx context.Context, c scionClient, repo string, issue scionIssue, held *conversationLease, in scionWorkInput) (string, error) {
	inputs, err := repositoryInputVersions(ctx, c, issue)
	if err != nil {
		return "", err
	}
	if !maps.Equal(held.inputs, inputs) {
		return "", errors.New("prerequisite versions changed; release, reclaim and review the latest revisions before delivery")
	}
	lease := &held.lease
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return "", err
	}
	if in.Content == "" {
		if held.path != "" || in.Branch == "" || !scionRevision.MatchString(in.Revision) || refs.tip(in.Branch) != in.Revision {
			return "", errors.New("provide the verified branch and its current commit for this delivery")
		}
		if lease.commit != "" && lease.commit != in.Revision {
			return "", errors.New("retry this delivery with its original commit")
		}
		lease.commit = in.Revision
		if !lease.checkpointed {
			args := lease.args()
			args["stage"], args["branch"], args["commit"] = "review", in.Branch, in.Revision
			args["progress"] = strings.TrimSpace(in.Progress)
			if args["progress"] == "" {
				args["progress"] = "Delivery ready for review"
			}
			if err := c.Call(ctx, "issue_claim_heartbeat", args, nil); err != nil {
				return "", err
			}
			lease.checkpointed = true
		}
		if err := c.Call(ctx, "issue_claim_complete", lease.args(), nil); err != nil {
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
	if held.base == "" {
		held.base, held.path = refs.tip(refs.Default), path
	}
	publicationScope := repo + "/" + lease.Run
	item := apitypes.ScionWorkItem{Number: issue.Number, Path: path, Base: held.base}
	key := scionPublicationKey(publicationScope, item)
	item.Branch = "task/" + key[:28]
	if lease.content != "" && lease.content != in.Content {
		return "", errors.New("retry this delivery with the original file content")
	}
	if lease.commit == "" && lease.content != "" {
		item.PublicationDigest = scionContentDigest(in.Content)
		lease.commit, _, err = recoverScionPublication(ctx, c, publicationScope, item)
		if err != nil {
			return "", err
		}
	}
	task := taskcore.Task{ScionIssue: issue.Number, ScionPath: path, ScionBase: held.base, ScionBranch: item.Branch, ScionCommit: lease.commit}
	if err := ensureScionBranch(ctx, c, task); err != nil {
		return "", err
	}
	if err := publishScionFile(ctx, c, lease, apitypes.Room{}, task, key, in.Content, held.base); err != nil {
		return "", err
	}
	return lease.commit, nil
}

func repositoryScionDeliveryPath(issue scionIssue, path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" && len(issue.Paths) == 1 {
		path = issue.Paths[0]
	}
	if path == "" || (len(issue.Paths) > 0 && !slices.Contains(issue.Paths, path)) ||
		checkScionPlan([]roomtask.PlanItem{{ScionPath: path}}, "") != nil {
		return "", errors.New("choose an allowed repository-relative file path for this issue")
	}
	return path, nil
}

func repositoryScionCheckpoint(issue scionIssue) scionProgress {
	if !scionDeliveryConfirmed(issue) {
		return scionProgress{}
	}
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
			if _, err := h.requireLandedScionReview(ctx, c, room, actor, current, repositoryScionCheckpoint(current), review); err != nil {
				return nil, fmt.Errorf("verify issue #%d: %w", n, err)
			}
		}
	case "branch_only":
		if repositoryScionCheckpoint(issue).Commit == "" {
			return nil, errors.New("confirm the delivered revision before reporting a branch result")
		}
	case "needs_attention":
	default:
		return nil, errors.New("invalid report outcome")
	}
	return h.im.ReportScionResult(room.ID, actor, topic, in.SourceID, in.Outcome == "needs_attention", in.Body)
}

func (h *Handler) repositoryScionReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	if checkpoint.Commit == "" || issue.Claim != nil {
		return review, errors.New("complete a repository delivery before reviewing it")
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return review, err
	}
	if in.Operation == "open_review" {
		if refs.Default == "" || refs.Default == checkpoint.Branch || refs.tip(checkpoint.Branch) != checkpoint.Commit {
			return review, errors.New("verify the delivery branch and target before opening a review")
		}
		err = c.Call(ctx, "review_create", map[string]any{
			"head": checkpoint.Commit, "source_branch": checkpoint.Branch, "target": refs.Default,
			"title": issue.Title, "description": fmt.Sprintf("Refs #%d", issue.Number),
			"request_id": scionKey(room.ScionRepository, checkpoint.Commit, issue.Number),
		}, &review)
	} else {
		number := in.ReviewNumber
		if number == 0 && issue.Submission != nil {
			number = issue.Submission.Review
		}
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
	if review.Number <= 0 || review.Head != checkpoint.Commit || review.Target != refs.Default {
		return review, errors.New("the review does not match this issue's delivery and target")
	}
	review.URL = fmt.Sprintf("%s/%s/reviews/%d", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), review.Number)
	if in.Operation != "merge_review" || review.State == "landed" {
		return review, nil
	}
	if review.State != "open" {
		return review, errors.New("the delivery review is closed")
	}
	if h.im.ScionFlowApprovalPending(room.ScionRepository, issue.Number, review.Head) {
		return review, errors.New("the flow stage is awaiting human approval")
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
