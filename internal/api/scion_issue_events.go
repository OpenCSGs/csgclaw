package api

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskcore"
)

// Use the room's passive event stream. No mention, thread root or inbox target
// is attached; an actual handoff is a separate message from the Agent.
func (h *Handler) scionIssueEvent(room apitypes.Room, actor string, issue int, action, version, title, assignee string) {
	if !room.IsScion() {
		return
	}
	if member := remoteMember(room, actor); member.ID != "" {
		actor = room.CoordinatorID
		assignee = member.Name
		if action == "claimed" {
			action = "remote_claimed"
		}
		if action == "delivered" {
			action = "remote_delivered"
		}
	}
	actor = h.resolveCSGClawParticipantUserID(actor)
	label := fmt.Sprintf("#%d", issue)
	if issue == 0 {
		label = "Scion"
	}
	data := map[string]any{"scion_action": action}
	if title != "" {
		data["issue_title"] = title
	}
	if assignee != "" {
		data["issue_assignee"] = assignee
	}
	_, err := h.im.DeliverEvent(im.DeliverEventRequest{
		RoomID: room.ID, SenderID: actor, Content: label + " · " + action,
		MessageID: scionKey(room.ID, "event/"+action+"/"+version, issue),
		Event:     &im.EventPayload{Key: "scion_issue_changed", ActorID: actor, Title: label}, Metadata: data,
	})
	if err != nil {
		slog.Warn("could not record Scion issue event", "room", room.ID, "issue", issue, "action", action, "error", err)
	}
}

func (h *Handler) scionClosedEvent(room apitypes.Room, actor string, issue scionIssue) {
	action := "closed"
	if issue.Reason == "not_planned" {
		action = "not_planned"
	}
	h.scionIssueEvent(room, actor, issue.Number, action, strconv.FormatInt(issue.ClosedAt, 10), issue.Title, "")
}

func (h *Handler) finishScionRoomIssue(ctx context.Context, c scionClient, room apitypes.Room, actor string, task taskcore.Task) error {
	closed, err := completeScionIssue(ctx, c, task, room)
	if err == nil && closed.Number > 0 {
		h.scionClosedEvent(room, actor, closed)
	}
	return err
}
