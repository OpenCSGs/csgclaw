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
	if usesRepositoryScionIssues(room) {
		c, err := h.connectScionAsAgent(ctx, room, actor)
		if err != nil {
			return err
		}
		defer c.Close()
		if _, err := scionGet(ctx, c, number); err != nil {
			return err
		}
		topic = platformText(args, "thread_root_id")
	} else {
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
	target := targets[0].ID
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
	if platformText(args, "client_message_id") == "" {
		key := "handoff\x00" + actor + "\x00" + target + "\x00" + body
		if usesRepositoryScionIssues(room) {
			key += "\x00" + dest.ThreadRootID
		}
		args["client_message_id"] = scionKey(room.ID, key, number)
	}
	return nil
}
