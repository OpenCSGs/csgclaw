package api

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

// Follow-up failures are separate from an already confirmed Scion write.
type scionFollowUp struct {
	Issue  int    `json:"issue_number"`
	Action string `json:"action"`
	Member string `json:"member_id,omitempty"`
	Status string `json:"status"`
}

func (h *Handler) sendScionFollowUp(room apitypes.Room, req im.DeliverEventRequest, follow scionFollowUp) scionFollowUp {
	follow.Status = "failed"
	if follow.Member == "" {
		return follow
	}
	req.RoomID = room.ID
	req.Event.TargetIDs = []string{follow.Member}
	req.Metadata["handoff_issue"] = strconv.Itoa(follow.Issue)
	req.Metadata["follow_up"] = follow.Action
	_, created, err := h.deliverScionHandoff(req)
	if err != nil {
		// Another closer may retry the same transition. IM correctly rejects
		// sender changes. Count only the exact recorded action and recipient.
		if existing, ok := h.im.MessageBody(room.ID, req.MessageID); ok && im.ScionHandoffIssue(existing) == follow.Issue &&
			existing.Metadata["follow_up"] == follow.Action && slices.Equal(existing.Event.TargetIDs, req.Event.TargetIDs) {
			follow.Status = "already_sent"
			return follow
		}
		slog.Warn("Scion follow-up not confirmed", "room", room.ID, "issue", follow.Issue, "action", follow.Action, "error", err)
		return follow
	}
	follow.Status = "already_sent"
	if created {
		follow.Status = "sent"
	}
	return follow
}

// Only an actual assignment of this issue to this worker can override
// the coordinator. A reviewer asking for a check is not the dispatcher.
func (h *Handler) scionDispatcher(room apitypes.Room, worker string, number int) string {
	for i := len(room.Messages) - 1; i >= 0; i-- {
		m := room.Messages[i]
		if im.ScionHandoffIssue(m) != number || !slices.Contains(m.Event.TargetIDs, worker) ||
			m.Metadata["follow_up"] != nil || (m.Metadata["prerequisite"] == nil && m.Metadata["revision"] != "") {
			continue
		}
		if m.RoomSequence > room.ScionIssueLinks[number].RetiredThrough && h.im.IsScionAgentMember(room.ID, m.SenderID) {
			return h.im.ResolveUserID(m.SenderID)
		}
		break
	}
	return h.im.ResolveUserID(im.ScionRoomCoordinator(room))
}

func (h *Handler) notifyScionDelivery(room apitypes.Room, actor string, issue *scionIssue, p scionProgress) {
	n := issue.Number
	if !usesRepositoryScionIssues(room) || remoteMember(room, actor).ID != "" || room.ScionIssueLinks[n].StopSourceID != "" {
		h.scionIssueEvent(room, actor, n, "delivered", p.Commit, issue.Title, "")
		return
	}
	sender := h.im.ResolveUserID(actor)
	target := h.scionDispatcher(room, sender, n)
	if target == sender || !h.im.IsScionAgentMember(room.ID, target) {
		h.scionIssueEvent(room, actor, n, "delivered", p.Commit, issue.Title, "")
		issue.FollowUps = []scionFollowUp{{Issue: n, Action: "verify", Status: "needs_attention"}}
		return
	}
	// The receipt includes the publication time, so a new delivery of the
	// same commit after rework is distinct from a retry of the same write.
	id := scionKey(room.ID, "delivery/"+scionReceipt(p), n)
	req := im.DeliverEventRequest{
		MessageID: id, SenderID: sender, Event: &im.EventPayload{Key: "scion_issue_changed", ActorID: sender, Title: fmt.Sprintf("#%d", n)},
		Content:  fmt.Sprintf("Verify delivery of #%d at %s on %s. Check acceptance and approvals before closing. Coordinate any remaining work.", n, p.Commit, p.Branch),
		Metadata: map[string]any{"scion_action": "delivered", "issue_title": issue.Title, "branch": p.Branch, "revision": p.Commit, "review_number": issue.WorkspaceReview},
	}
	issue.FollowUps = []scionFollowUp{h.sendScionFollowUp(room, req, scionFollowUp{Issue: n, Member: target, Action: "verify"})}
}

// Resolve assignees by delegated subject, never by display name. A stale,
// external or ambiguous assignment needs coordination, not a guessed owner.
func (h *Handler) scionSuccessorOwner(ctx context.Context, room apitypes.Room, assignees []string) string {
	if len(assignees) != 1 {
		return ""
	}
	var agent string
	if h.apps != nil {
		resource, account, err := h.activeScionAccount(ctx)
		if err != nil {
			return ""
		}
		for _, id := range h.apps.ScionRoomIdentities(resource) {
			if id.Subject == assignees[0] && id.Owner == account.Subject && !id.Revoked && id.Token != "" && id.ExpiresAt.After(time.Now()) &&
				scionIdentityRepoKey(id.Repository) == scionIdentityRepoKey(room.ScionRepository) {
				agent = id.AgentID
				break
			}
		}
	}
	if agent != "" {
		for _, member := range room.Members {
			if h.im.IsScionAgentMember(room.ID, member) && h.scionRoomAgentID(member) == agent {
				return h.im.ResolveUserID(member)
			}
		}
	}
	return ""
}

func (h *Handler) notifyScionSuccessors(ctx context.Context, c scionClient, room apitypes.Room, actor string, closed scionIssue) []scionFollowUp {
	if !usesRepositoryScionIssues(room) || room.Archived || (room.AutonomousState != nil && room.AutonomousState.Paused) ||
		closed.State != "closed" || closed.Reason != "completed" || closed.Kind == "epic" || !inScionRoomRepository(room, closed.Repository) {
		return nil
	}
	if link, ok := room.ScionIssueLinks[closed.Number]; !ok || link.StopSourceID != "" {
		return nil
	}
	graph, err := readScionGraph(ctx, c)
	if err != nil || graph.Truncated {
		return []scionFollowUp{{Issue: closed.Number, Action: "check_dependencies", Status: "failed"}}
	}
	var result []scionFollowUp
	seen := map[int]bool{}
	for _, edge := range graph.Edges {
		n := edge.To
		link, linked := room.ScionIssueLinks[n]
		if edge.Kind != "blocked_by" || edge.From != closed.Number || n <= 0 || n == closed.Number || seen[n] ||
			!inScionRoomRepository(room, edge.FromRepo) || !inScionRoomRepository(room, edge.ToRepo) ||
			!linked || link.StopSourceID != "" || room.ScionRemoteTasks[n].Active() {
			continue
		}
		seen[n] = true
		next, err := scionGet(ctx, c, n)
		if err != nil {
			result = append(result, scionFollowUp{Issue: n, Action: "check_dependencies", Status: "failed"})
			continue
		}
		if !inScionRoomRepository(room, next.Repository) || !readyForScionAssignment(next, link) {
			continue
		}
		inputs, err := readRepositoryInputs(ctx, c, room, next)
		if err != nil {
			result = append(result, scionFollowUp{Issue: n, Action: "check_dependencies", Status: "failed"})
			continue
		}
		if _, ok := inputs.versions[closed.Number]; !ok {
			continue
		}
		last := inputs.lastNumber
		rev := inputs.versions[last]
		target := h.scionSuccessorOwner(ctx, room, next.Assignees)
		action := "start"
		body := fmt.Sprintf("Issue #%d is ready after #%d. Verify the assignment, dependencies and input revisions, then continue the assigned task.", n, last)
		if target == "" {
			target = h.im.ResolveUserID(im.ScionRoomCoordinator(room))
			action = "assign"
			body = fmt.Sprintf("Issue #%d is ready after #%d. Check ownership and arrange the next handoff. Preserve existing assignments.", n, last)
		}
		sender := h.im.ResolveUserID(actor)
		id := scionKey(room.ID, fmt.Sprintf("ready/%d/%d/%s/%s", last, inputs.lastClosedAt, rev, link.RestartSourceID), n)
		req := im.DeliverEventRequest{MessageID: id, SenderID: sender, Content: body,
			Event:    &im.EventPayload{Key: im.ScionHandoffEventKey, ActorID: sender, Title: fmt.Sprintf("#%d", n)},
			Metadata: map[string]any{"issue_title": next.Title, "prerequisite": last, "revision": rev},
		}
		result = append(result, h.sendScionFollowUp(room, req, scionFollowUp{Issue: n, Action: action, Member: target}))
	}
	return result
}

func readyForScionAssignment(issue scionIssue, link apitypes.ScionIssueLink) bool {
	return issue.Kind != "epic" && issue.State == "open" && issue.Lane == "ready" &&
		issue.Claim == nil && issue.Submission == nil && !issue.BlockedTriage && issue.EffectiveLane != "blocked" &&
		issue.DeferredUntil <= time.Now().UnixMilli() && linkedScionCheckpoint(issue, link).Commit == ""
}
