package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/scion/issue"
)

// A long build may make no room tool calls. Match the worker's running turn,
// including the source of a direct mention before a thread has been created.
func (h *Handler) scionTurnRunning(roomID string, held *conversationLease) bool {
	reader, ok := h.participantWork.(roomWorkReader)
	if !ok {
		return false
	}
	owner := h.participantBridgeTargetForRoomMember(held.owner)
	topic := h.im.ScionIssueTopic(roomID, held.lease.Number)
	for _, work := range reader.ActiveWork(roomID) {
		if work.RoomID != roomID || !owner.matches(work.ParticipantID) {
			continue
		}
		if held.sourceID != "" && work.RequestID == held.sourceID || topic != "" && work.ThreadRootID == topic {
			return true
		}
	}
	return false
}

func (h *Handler) renewConversationLease(room apitypes.Room, key string, held *conversationLease) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-h.eventStreamShutdown:
			return
		case <-ticker.C:
			unlock := h.scionRooms.lock(room.ID)
			keep := h.renewScionClaim(room, key, held, time.Now())
			unlock()
			if !keep {
				return
			}
		}
	}
}

// Called under the room lock. A failed transport does not invalidate a handle.
// The server's fence is authoritative even when another run has the same name.
func (h *Handler) renewScionClaim(room apitypes.Room, key string, held *conversationLease, now time.Time) bool {
	if current, _ := h.scionRooms.leases.Load(key); current != held || held.turnStopped || held.lease.finished || held.stopUnconfirmed {
		return false
	}
	live, ok := h.im.Room(room.ID)
	enabled := ok && live.ScionRepository == room.ScionRepository && !live.Archived &&
		(live.AutonomousState == nil || !live.AutonomousState.Paused) && live.ScionIssueLinks[held.lease.Number].StopSourceID == ""
	task := live.ScionRemoteTasks[held.lease.Number]
	remote := task.Active() && task.MemberID == held.owner
	running := remote || h.scionTurnRunning(room.ID, held)
	member := remote && remoteMember(live, held.owner).ID != ""
	owner := h.participantBridgeTargetForRoomMember(held.owner)
	for _, id := range live.Members {
		if owner.matches(id) {
			member = true
			break
		}
	}
	activity := issue.Activity{LastUse: held.touched, Running: running, Remote: remote, Enabled: enabled && member}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := h.connectScionExecutor(ctx, room, held.owner)
	if err == nil {
		defer c.Close()
	}
	if !activity.Renew(now) {
		if err == nil {
			_ = c.Call(ctx, "issue_claim_release", held.lease.args(), nil)
		}
		h.scionRooms.leases.Delete(key)
		return false
	}
	if running {
		held.touched = now
	}
	if err == nil {
		err = c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil)
	}
	if err == nil {
		held.renewalPending = false
		return true
	}
	if !errors.Is(err, issue.ErrLost) {
		held.renewalPending = true
		if c == nil || ctx.Err() != nil {
			return true
		}
		current, readErr := scionGet(ctx, c, held.lease.Number)
		if readErr != nil || !h.scionClaimChanged(live, held, current) {
			return true
		}
	}
	// A terminal server rejection is different from an offline heartbeat.
	h.scionRooms.leases.Delete(key)
	if running && !remote {
		h.stopScionTurn(ctx, live, held, nil)
	}
	h.scionIssueEvent(live, held.owner, held.lease.Number, "released", held.lease.Run, "", "")
	return false
}

// Consult Scion on an ambiguous heartbeat failure. A transport failure alone
// cannot tell us that a claim was released or transferred.
func (h *Handler) scionClaimChanged(room apitypes.Room, held *conversationLease, current scionIssue) bool {
	if current.Claim == nil {
		return true
	}
	holder := current.Claim.Agent
	return holder != "" && holder != h.scionRoomAgentID(held.owner) && !(remoteMember(room, held.owner).ID != "" && holder == held.owner)
}

func scionClaimError(current scionIssue, held *conversationLease, actor string) error {
	switch {
	case current.Submission != nil:
		return fmt.Errorf("issue #%d is submitted to review #%d. Inspect review_status before resuming", current.Number, current.Submission.Review)
	case current.Claim == nil && held != nil:
		return fmt.Errorf("Scion no longer has an active claim for #%d. Preserve local changes, inspect its checkpoint and reclaim only if still ready", current.Number)
	case current.Claim == nil:
		return fmt.Errorf("no current work handle or active claim for #%d. Check readiness and claim the repository issue before editing", current.Number)
	case held == nil:
		return fmt.Errorf("claim the repository issue only after the active lease held by %q ends. This room has no matching work handle", current.Claim.Agent)
	case held.owner != actor:
		return fmt.Errorf("claim the repository issue only after %q releases it. The active handle belongs to another member", current.Claim.Agent)
	default:
		return fmt.Errorf("Scion reports %q as holder of #%d. Stop this superseded execution and inspect the assignment", current.Claim.Agent, current.Number)
	}
}
