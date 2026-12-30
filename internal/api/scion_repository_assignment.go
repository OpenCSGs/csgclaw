package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
)

func (h *Handler) repositoryScionAssignee(ctx context.Context, c scionClient, room apitypes.Room, owner string, current []string) (string, string, error) {
	member := h.resolveCSGClawParticipantUserID(strings.TrimSpace(owner))
	if !h.im.IsScionAgentMember(room.ID, member) {
		return "", "", errors.New("provide the owner_id of an active Agent in this room. For a human colleague, resolve the Scion account with room_scion_people and use native issue_update through room_scion_call")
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
