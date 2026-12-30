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

// Passive activity. A verified repository delivery uses notifyScionDelivery
// instead so the same visible event can address the member who checks it.
func (h *Handler) scionIssueEvent(room apitypes.Room, actor string, issue int, action, version, title, assignee string) string {
	return h.recordScionIssueEvent(room, actor, issue, action, version, title, assignee, false)
}

func (h *Handler) recordScionIssueEvent(room apitypes.Room, actor string, issue int, action, version, title, assignee string, stopUnconfirmed bool) string {
	if !room.IsScion() {
		return ""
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
	if stopUnconfirmed {
		data["stop_unconfirmed"] = true
	}
	if title != "" {
		data["issue_title"] = title
	}
	if assignee != "" {
		data["issue_assignee"] = assignee
	}
	content := label + " · " + action
	if action == "user_stopped" {
		content = label + " · User requested a stop"
		if room.Locale == "zh" || room.Locale == "zh-CN" {
			content = label + " · 用户已要求停止本次执行"
		}
	}
	event, err := h.im.DeliverEvent(im.DeliverEventRequest{
		RoomID: room.ID, SenderID: actor, Content: content,
		MessageID: scionKey(room.ID, "event/"+action+"/"+version, issue),
		Event:     &im.EventPayload{Key: "scion_issue_changed", ActorID: actor, Title: label}, Metadata: data,
	})
	if err != nil {
		slog.Warn("could not record Scion issue event", "room", room.ID, "issue", issue, "action", action, "error", err)
		return ""
	}
	return event.ID
}

func (h *Handler) scionClosedEvent(room apitypes.Room, actor string, issue scionIssue) {
	h.scionClosureEvent(room, actor, issue, false)
}

func (h *Handler) scionClosureEvent(room apitypes.Room, actor string, issue scionIssue, stopUnconfirmed bool) {
	action := "closed"
	if issue.Reason == "not_planned" {
		action = "not_planned"
	}
	h.recordScionIssueEvent(room, actor, issue.Number, action, strconv.FormatInt(issue.ClosedAt, 10), issue.Title, "", stopUnconfirmed)
}

func (h *Handler) finishScionRoomIssue(ctx context.Context, c scionClient, room apitypes.Room, actor string, task taskcore.Task) error {
	closed, err := completeScionIssue(ctx, c, task, room)
	if err == nil && closed.Number > 0 {
		h.scionClosedEvent(room, actor, closed)
	}
	return err
}
