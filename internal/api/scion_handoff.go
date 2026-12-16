package api

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A handoff is a normal, Agent-authored thread message. An issue notice that
// triggered this turn must not redirect this explicit send back to Scion.
func (h *Handler) prepareScionHandoff(ctx context.Context, args map[string]any, actor string) error {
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
		revision, err = handoffRevision(issue)
		if err != nil {
			return err
		}
		if p := linkedScionCheckpoint(issue, room.ScionIssueLinks[number]); p.Commit != "" {
			revision = p.Commit
		}
		if revision == "" && latestScionProgress(issue).Commit != "" && !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			return fmt.Errorf("issue #%d has an unconfirmed file. Verify it and deliver the existing branch before handing it off", number)
		}
		if next > 0 {
			if issue.State != "closed" || issue.Reason != "completed" || revision == "" {
				return fmt.Errorf("finish review and close #%d before assigning #%d", number, next)
			}
			if linked := h.im.ScionIssueTopic(room.ID, next); linked != "" && linked != topic {
				return errors.New("the next issue belongs to another task topic")
			}
			issue, err = scionGet(ctx, c, next)
			if err != nil {
				return err
			}
		}
		if revision == "" || next > 0 {
			if issue.Kind == "epic" || issue.Lane != "ready" || issue.State != "open" || issue.Claim != nil || issue.Submission != nil || issue.BlockedTriage || issue.EffectiveLane == "blocked" || linkedScionCheckpoint(issue, room.ScionIssueLinks[issue.Number]).Commit != "" {
				return fmt.Errorf("issue #%d is not ready for assignment", issue.Number)
			}
			if _, err := repositoryInputVersions(ctx, c, issue); err != nil {
				return err
			}
		} else if issue.State == "open" && target != room.CoordinatorID {
			return fmt.Errorf("send #%d to the coordinator for acceptance. Wait for closure before notifying downstream owners", number)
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
	if topic == "" {
		return errors.New("choose the task's conversation topic with thread_root_id")
	}
	dest, _, err := h.im.ScionMessageDestination(room.ID, "", "", topic, target, body)
	if err != nil {
		return err
	}
	if dest.ThreadRootID == "" || dest.Issue != 0 {
		return errors.New("the original task topic is unavailable")
	}
	if chosen := platformText(args, "thread_root_id"); chosen != "" && chosen != dest.ThreadRootID {
		return errors.New("send this handoff in the issue's original task topic")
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
	args["mention_id"], args["thread_root_id"] = target, dest.ThreadRootID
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
			key += "\x00" + dest.ThreadRootID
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
