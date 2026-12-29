package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

var scionIssueKinds = []string{"task", "epic", "feature", "bug", "chore", "decision"}

func (h *Handler) createScionWork(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput) (any, error) {
	if in.Kind == "" {
		in.Kind = "task"
	}
	epic := in.Kind == "epic"
	if !slices.Contains(scionIssueKinds, in.Kind) || (epic && !room.IsScion()) {
		return nil, errors.New("invalid issue kind for this room")
	}
	if room.IsScion() && (epic || room.Flow == nil) && !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
		return nil, errors.New("ask the Scion coordinator to create new issues in the task topic")
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Path = strings.TrimSpace(in.Path)
	in.OwnerID = strings.TrimSpace(in.OwnerID)
	if in.Title == "" {
		return nil, errors.New("provide an issue title")
	}
	if epic && (in.Path != "" || in.FlowStage != "" || in.OwnerID != "") {
		return nil, errors.New("assign file paths and stage owners to the epic's deliverables")
	}
	repositoryWork := usesRepositoryScionIssues(room)
	if !epic && ((!repositoryWork && in.Path == "") || in.Path != "" && checkScionPlan([]roomtask.PlanItem{{ScionPath: in.Path}}, "") != nil) {
		return nil, errors.New("provide a title and a repository-relative file path")
	}
	if room.Flow == nil && in.FlowStage != "" {
		return nil, errors.New("this room has no collaboration flow")
	}
	if room.Flow != nil && epic {
		for _, w := range room.ScionWork {
			if w.Kind == "epic" {
				return w, nil
			}
		}
	}
	if room.Flow != nil && !epic {
		if existing, err := h.prepareFlowStage(ctx, c, room, actor, &in); err != nil || existing != nil {
			if existing != nil {
				return *existing, nil
			}
			return nil, err
		}
		in.OwnerID = room.Flow.Stage(in.FlowStage).Owner
		// A configured flow has one set of stages and one shared goal.
		if in.Parent == 0 {
			for _, w := range room.ScionWork {
				if w.Kind == "epic" {
					in.Parent = w.Number
					break
				}
			}
		}
	}
	if !repositoryWork && in.OwnerID != "" {
		in.OwnerID = h.resolveCSGClawParticipantUserID(in.OwnerID)
		if !h.im.IsScionAgentMember(room.ID, in.OwnerID) {
			return nil, errors.New("assign the work to an Agent in this room")
		}
	}
	topic, err := h.im.ScionWorkTopic(room.ID, in.SourceID)
	if err != nil && (!repositoryWork || !errors.Is(err, im.ErrScionWorkSourceUnavailable)) {
		return nil, err
	}
	// Repository issues can be created from a comment or without a chat
	// source. A missing message must not prevent creation.
	if repositoryWork && topic == "" && in.Parent > 0 {
		topic = h.im.ScionIssueTopic(room.ID, in.Parent)
	}
	// Preserve the keys of earlier task issues so existing retries stay idempotent.
	workKey := in.Title + "\x00" + in.Path
	if topic != "" {
		workKey = topic + "\x00" + workKey
	} else if repositoryWork && in.Parent > 0 {
		workKey = fmt.Sprintf("parent:%d\x00%s", in.Parent, workKey)
	}
	if in.FlowStage != "" {
		workKey = "stage\x00" + in.FlowStage
	}
	item := apitypes.ScionWorkItem{Kind: in.Kind, ThreadRootID: topic, Path: in.Path, Stage: in.FlowStage, OwnerID: in.OwnerID}
	key := scionKey(room.ID, workKey, 0)
	args := map[string]any{"title": in.Title, "body": in.Body, "kind": in.Kind, "blocked_by": in.Blockers, "idempotency_key": key}
	if in.Blockers == nil {
		args["blocked_by"] = []int{}
	}
	if !repositoryWork && !epic {
		refs, err := scionBranches(ctx, c)
		if err != nil {
			return nil, err
		}
		item.Base = refs.tip(refs.Default)
		if !scionRevision.MatchString(item.Base) {
			return nil, errors.New("initialize a default branch first")
		}
		item.Branch = "task/" + key[:20]
	}
	if in.Parent > 0 {
		args["parent"] = in.Parent
	}
	if in.Acceptance != "" {
		args["acceptance"] = in.Acceptance
	}
	var assignees []string
	if repositoryWork && !epic && in.OwnerID != "" {
		member, subject, err := h.repositoryScionAssignee(ctx, c, room, in.OwnerID, nil)
		if err != nil {
			return nil, err
		}
		in.OwnerID, assignees = member, []string{subject}
		args["assignees"] = assignees
	}
	var issue scionIssue
	if err := c.Call(ctx, "issue_create", args, &issue); err != nil {
		return nil, err
	}
	if repositoryWork {
		if issue.Number <= 0 || issue.State == "" {
			return nil, errors.New("Scion did not confirm issue creation")
		}
		// Preserve a confirmed issue even when assignment failed. A retry must
		// recover the existing number instead of presenting an empty room.
		// When no source is available, the existing creation event gives
		// later handoffs a visible topic without inventing a chat message.
		created := h.scionIssueEvent(room, actor, issue.Number, "created", "", in.Title, in.OwnerID)
		if topic == "" {
			topic = created
		}
		if !epic && topic != "" {
			if err := h.im.LinkScionIssue(room.ID, issue.Number, topic, 0); err != nil {
				return nil, err
			}
		}
		if len(assignees) > 0 && !slices.Equal(issue.Assignees, assignees) {
			return nil, fmt.Errorf("Scion returned issue #%d without the requested assignee; inspect and assign that issue before handing it off", issue.Number)
		}
		return issue, nil
	}
	for _, w := range room.ScionWork {
		if w.Number == issue.Number {
			return w, nil
		}
	}
	item.Number = issue.Number
	if err := h.im.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
		return nil, err
	}
	h.scionIssueEvent(room, actor, item.Number, "created", "", in.Title, item.OwnerID)
	return item, nil
}

func (h *Handler) closeScionEpic(ctx context.Context, c scionClient, room apitypes.Room, actor string, number int) (scionIssue, error) {
	issue, err := scionGet(ctx, c, number)
	if err != nil || issue.State == "closed" && issue.Reason == "completed" {
		return issue, err
	}
	children := issue.ChildSummary
	if issue.Kind != "epic" || issue.State != "open" || children == nil || children.Total == 0 || children.Done != children.Total {
		return issue, errors.New("complete and verify the epic's children before closing it")
	}
	err = c.Call(ctx, "issue_update", map[string]any{"number": number, "state": "closed", "close_reason": "completed"}, &issue)
	if err == nil && (issue.Number != number || issue.State != "closed" || issue.Reason != "completed") {
		err = errors.New("Scion epic closure not confirmed")
	}
	if err == nil {
		h.scionClosedEvent(room, actor, issue)
	}
	return issue, err
}
