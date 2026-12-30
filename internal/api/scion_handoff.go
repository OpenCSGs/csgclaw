package api

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

// Publish one assignment event with the new owner's instructions.
// The old worker receives context only. The new worker gets the usual handoff.
func (h *Handler) notifyScionReassignment(ctx context.Context, room apitypes.Room, actor, member string, issue scionIssue, in scionWorkInput) error {
	topic := h.im.ScionIssueTopic(room.ID, issue.Number)
	current, _ := h.im.Room(room.ID)
	link := current.ScionIssueLinks[issue.Number]
	source, _ := h.im.MessageBody(room.ID, in.SourceID)
	stop := fmt.Sprintf("Your previous work on #%d has stopped. Do not continue that assignment.", issue.Number)
	start := fmt.Sprintf("Claim #%d and verify the existing workspace files before editing.", issue.Number)
	if strings.HasPrefix(room.Locale, "zh") || strings.ContainsAny(source.Content, "指派交给改派重新转给") {
		stop = fmt.Sprintf("#%d 的上一次执行已停止，请勿继续旧任务。", issue.Number)
		start = fmt.Sprintf("请重新认领 #%d，先核对工作区已有文件，再继续执行。", issue.Number)
	}
	if note := strings.TrimSpace(in.Content); note != "" {
		start += "\n" + note
	}
	if link.RestartSourceID == in.SourceID && link.RetiredOwner != "" {
		// A same-worker restart must route only the new handoff event.
		sameWorker := h.participantBridgeTargetForRoomMember(link.RetiredOwner).matches(member)
		if err := h.sendScionStopNotice(room, actor, link.RetiredOwner, topic, in.SourceID, issue.Number, stop, sameWorker); err != nil {
			return fmt.Errorf("assignment saved but the previous worker's notice failed: %w", err)
		}
	}
	if h.participantBridgeTargetForRoomMember(actor).matches(member) {
		h.scionIssueEvent(room, actor, issue.Number, "assigned", in.SourceID, issue.Title, member)
		return nil
	}
	args := map[string]any{"room_id": room.ID, "handoff_issue": issue.Number, "mention_id": member, "content": start}
	if err := h.checkScionHandoff(ctx, args, actor, false); err != nil {
		return fmt.Errorf("assignment saved but the issue is not ready for handoff: %w", err)
	}
	sender := h.im.ResolveUserID(actor)
	req := im.DeliverEventRequest{
		MessageID: scionKey(room.ID, "event/assigned/"+in.SourceID, issue.Number),
		SenderID:  sender, Content: start,
		Event:    &im.EventPayload{Key: "scion_issue_changed", ActorID: sender, Title: fmt.Sprintf("#%d", issue.Number)},
		Metadata: map[string]any{"scion_action": "assigned", "issue_title": issue.Title, "issue_assignee": member},
	}
	result := h.sendScionFollowUp(room, req, scionFollowUp{Issue: issue.Number, Member: h.im.ResolveUserID(member), Action: "claim"})
	if result.Status == "failed" {
		return errors.New("assignment saved but the new worker's notice failed")
	}
	return nil
}

// Preserve the old execution's unread scope for stopping it. This control
// message is inbox-only and cannot start a new turn.
func (h *Handler) sendScionStopNotice(room apitypes.Room, actor, target, topic, source string, number int, body string, skipRouting bool) error {
	request := im.CreateMessageRequest{RoomID: room.ID, SenderID: actor, MentionID: target, Content: body,
		Metadata:        map[string]any{im.ScionStopNoticeKey: true, "csgclaw": map[string]any{"delivery_kind": "autonomous_task_update"}},
		ClientMessageID: scionKey(room.ID, "stop/"+source+"/"+target, number)}
	if topic != "" {
		request.RelatesTo = &im.MessageRelation{RelType: im.RelationTypeThread, EventID: topic}
	}
	message, created, err := h.im.CreateMessageOnce(request)
	if created {
		h.publishMessageCreatedEvent(room.ID, message.SenderID, message, skipRouting)
	}
	return err
}

// Keep the legacy message_send handoff parameters and version checks. In a
// repository room the validated request becomes the same targeted event as
// a room_scion_work handoff, without posting another chat message.
func (h *Handler) sendScionIssueHandoff(room apitypes.Room, actor string, args map[string]any) (im.Message, error) {
	n, _ := strconv.Atoi(fmt.Sprint(args["handoff_issue"]))
	sender, target := h.im.ResolveUserID(actor), platformText(args, "mention_id")
	metadata := map[string]any{"revision": platformText(args, "handoff_revision")}
	if next, _ := strconv.Atoi(fmt.Sprint(args["next_issue"])); next > 0 {
		metadata["prerequisite"] = n
		n = next
	}
	metadata["handoff_issue"] = strconv.Itoa(n)
	id := scionKey(room.ID, "issue-handoff/"+sender+"/"+target+"/"+platformText(args, "client_message_id"), n)
	// A retry of a versioned request may use different wording.
	if prev, ok := h.im.MessageBody(room.ID, id); ok && im.ScionHandoffIssue(prev) == n && prev.SenderID == sender && prev.Metadata["revision"] == metadata["revision"] {
		return prev, nil
	}
	m, _, err := h.deliverScionHandoff(im.DeliverEventRequest{
		RoomID: room.ID, SenderID: sender, MessageID: id, Content: platformText(args, "content"), Metadata: metadata,
		Event: &im.EventPayload{Key: im.ScionHandoffEventKey, ActorID: sender, TargetIDs: []string{target}, Title: fmt.Sprintf("#%d", n)},
	})
	return m, err
}

func (h *Handler) prepareScionHandoff(ctx context.Context, args map[string]any, actor string) error {
	return h.checkScionHandoff(ctx, args, actor, true)
}

// Only an explicit discussion post needs a topic. Event delivery still
// checks dependencies, ownership, stop state and the current revision.
func (h *Handler) checkScionHandoff(ctx context.Context, args map[string]any, actor string, post bool) error {
	number, err := strconv.Atoi(fmt.Sprint(args["handoff_issue"]))
	room, ok := h.im.Room(platformText(args, "room_id"))
	if err != nil || number <= 0 || !ok || !room.IsScion() || room.Archived {
		return errors.New("handoff_issue requires an issue in an active Scion room")
	}
	body := platformText(args, "content")
	if body == "" {
		return errors.New("describe the next action in the handoff")
	}
	targets, err := h.scionCommentTargets(room, h.im.ResolveUserID(actor), []string{platformText(args, "mention_id")})
	if err != nil {
		return err
	}
	topic := ""
	revision := ""
	target := targets[0].ID
	next := 0
	if raw, ok := args["next_issue"]; ok {
		next, err = strconv.Atoi(fmt.Sprint(raw))
		if err != nil || next <= 0 || next == number || !usesRepositoryScionIssues(room) {
			return errors.New("next_issue must identify a different repository task")
		}
	}
	if usesRepositoryScionIssues(room) {
		c, err := h.connectScionAsAgent(ctx, room, actor)
		if err != nil {
			return err
		}
		defer c.Close()
		issue, err := scionGet(ctx, c, number)
		if err != nil {
			return err
		}
		topic = h.im.ScionIssueTopic(room.ID, number)
		if requested := platformText(args, "thread_root_id"); requested != "" {
			if topic != "" && topic != requested {
				return errors.New("send this handoff in the issue's original task topic")
			}
			topic = requested
		}
		if _, err := handoffRevision(issue); err != nil {
			return err
		}
		revision, err = repositoryDeliveryRevision(ctx, c, room, issue)
		if err != nil {
			return err
		}
		if expected := platformText(args, "handoff_revision"); expected != "" && expected != revision {
			return errors.New("the handoff version changed. Refresh the issue before notifying anyone")
		}
		if revision == "" && latestScionProgress(issue).Commit != "" && !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			return fmt.Errorf("issue #%d has an unconfirmed file. Verify it and deliver the existing branch before handing it off", number)
		}
		if next > 0 {
			if issue.State != "closed" || issue.Reason != "completed" || revision == "" {
				return fmt.Errorf("finish review and close #%d before assigning #%d", number, next)
			}
			if linked := h.im.ScionIssueTopic(room.ID, next); post && linked != "" && linked != topic {
				return errors.New("the next issue belongs to another task topic")
			}
			issue, err = scionGet(ctx, c, next)
			if err != nil {
				return err
			}
		}
		if issue.State == "open" && room.ScionIssueLinks[issue.Number].StopSourceID != "" {
			return fmt.Errorf("the user stopped #%d. Wait for a fresh assignment before handing off", issue.Number)
		}
		// A review or a revision request on this delivery can happen while the
		// issue is open. Only starting a different issue requires closure.
		if revision == "" || next > 0 {
			if !readyForScionAssignment(issue, room.ScionIssueLinks[issue.Number]) {
				return fmt.Errorf("issue #%d is not ready for assignment", issue.Number)
			}
			if _, err := repositoryInputVersions(ctx, c, room, issue); err != nil {
				return err
			}
		}
	} else {
		c, err := h.connectScionAsAgent(ctx, room, actor)
		if err != nil {
			return err
		}
		defer c.Close()
		if err := checkScionWorkNotCancelled(ctx, c, number); err != nil {
			return err
		}
		for _, work := range room.ScionWork {
			if work.Number == number {
				topic = work.ThreadRootID
				break
			}
		}
	}
	if !post {
		return nil
	}
	if usesRepositoryScionIssues(room) {
		args["handoff_revision"] = revision
		delete(args, "thread_root_id")
	} else {
		dest, _, err := h.im.ScionMessageDestination(room.ID, "", topic, target, body)
		if err != nil {
			return err
		}
		if dest.ThreadRootID == "" || dest.Issue != 0 {
			return errors.New("the original task topic is unavailable")
		}
		if chosen := platformText(args, "thread_root_id"); chosen != "" && chosen != dest.ThreadRootID {
			return errors.New("send this handoff in the issue's original task topic")
		}
		args["thread_root_id"] = dest.ThreadRootID
	}
	parts := strings.Split(room.ScionRepository, "/")
	if len(parts) >= 3 && parts[0] == "user" {
		parts = parts[1:]
	}
	prefix := "/"
	switch parts[0] {
	case "src", "login", "search", "settings", "profile", "users", "orgs", "admin", "assets", "hub", "ci", "mcp", "oauth", ".well-known":
		prefix = "/src/"
	}
	link := fmt.Sprintf("%s%s%s/issues/%d", scionOrigin, prefix, strings.Join(parts, "/"), number)
	args["mention_id"] = target
	if !strings.Contains(body, fmt.Sprintf("[#%d](%s)", number, link)) {
		args["content"] = fmt.Sprintf("%s\n\n[#%d](%s)", body, number, link)
	}
	if revision != "" {
		// A delivery can trigger multiple tasks for the same recipient.
		// Fall back to revision-based deduplication for callers without an ID.
		if platformText(args, "client_message_id") == "" {
			key := "delivery-handoff\x00" + target + "\x00" + revision
			if next > 0 {
				key += "\x00" + strconv.Itoa(next)
			}
			args["client_message_id"] = scionKey(room.ID, key, number)
		}
		versionURL := fmt.Sprintf("%s%s%s/commit/%s", scionOrigin, prefix, strings.Join(parts, "/"), revision)
		if !strings.Contains(body, versionURL) {
			args["content"] = fmt.Sprintf("%s · [%s](%s)", args["content"], revision[:8], versionURL)
		}
	} else if platformText(args, "client_message_id") == "" {
		key := "handoff\x00" + actor + "\x00" + target + "\x00" + body
		if usesRepositoryScionIssues(room) {
			key += "\x00" + topic
			// Identical instructions after a restart need a fresh message.
			if source := room.ScionIssueLinks[number].RestartSourceID; source != "" {
				key += "\x00" + source
			}
		}
		args["client_message_id"] = scionKey(room.ID, key, number)
	}
	return nil
}

func handoffRevision(issue scionIssue) (string, error) {
	for _, r := range issue.Relations {
		if r.Kind == "blocked_by" && (r.State != "closed" || r.Reason == "not_planned") {
			return "", fmt.Errorf("resolve prerequisite #%d before handoff", r.Number)
		}
	}
	if issue.BlockedTriage || issue.EffectiveLane == "blocked" || issue.Lane == "blocked" {
		return "", errors.New("resolve the blocked issue before handoff")
	}
	if issue.State == "open" && issue.Lane == "ready" && issue.Claim == nil {
		return "", nil
	}
	if revision := repositoryScionCheckpoint(issue).Commit; revision != "" {
		return revision, nil
	}
	return "", errors.New("hand off a ready assignment or a confirmed delivery with a revision")
}
