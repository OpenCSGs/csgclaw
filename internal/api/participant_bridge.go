package api

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/taskmeta"
	"csgclaw/internal/worklease"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const (
	participantReplayWindow      = 30 * time.Minute
	participantHeartbeatInterval = 15 * time.Second

	participantActivityTurnTTL             = 10 * time.Minute
	participantActivityTurnPlaceholderText = "\u200b"
	participantAgentActivityType           = "com.opencsg.csgclaw.agent.activity"
	participantAgentToolMsgType            = "com.opencsg.csgclaw.agent.tool"
	participantAgentActionMsgType          = "com.opencsg.csgclaw.agent.action"
)

type participantActivityTurn struct {
	rootMessageID string
	updatedAt     time.Time
}

func (h *Handler) PublishParticipantEvent(evt im.Event) {
	if h.participantBridge == nil || h.im == nil || evt.SkipParticipantRouting {
		return
	}
	if evt.Type != im.EventTypeMessageCreated || evt.Message == nil || evt.Sender == nil {
		return
	}
	// Settling an in-chat desktop request updates the original message only.
	if evt.MessageOperation == im.MessageUpdate {
		metadata, _ := evt.Message.Metadata["csgclaw"].(map[string]any)
		if metadata["delivery_kind"] == "computer_use_request" {
			return
		}
	}
	room, ok := h.im.Room(evt.RoomID)
	if !ok || isRelaySessionTranscript(room, *evt.Message) {
		return
	}
	defer func() {
		state := h.diagnosticDeliveryState(evt.RoomID, evt.Message.ID)
		if _, reset, _ := participantMessageReset(*evt.Message); reset {
			state = "no_execution"
		}
		h.im.Diagnostics().SourceDispatched(evt.RoomID, evt.Message.ID, state)
	}()
	if isParticipantControlRecord(*evt.Message) && h.roomTaskSvc != nil {
		metadata, _ := evt.Message.Metadata["csgclaw"].(map[string]any)
		if metadata["delivery_kind"] == "turn_stopped" {
			taskID := taskmeta.ID(evt.Message.Metadata)
			attempt := taskmeta.Attempt(evt.Message.Metadata)
			if taskID == "" {
				taskID = h.roomTaskIDForSource(evt.RoomID, metadata["request_id"])
			}
			if attempt < 1 {
				attempt = h.roomTaskAttemptForSource(evt.RoomID, metadata["request_id"])
			}
			if err := h.roomTaskSvc.WorkerStopped(evt.RoomID, taskID, h.participantBridgeTargetForRoomMember(evt.Message.SenderID).bridgeID, attempt); err != nil {
				slog.Warn("record stopped room task", "room_id", evt.RoomID, "error", err)
			}
		}
	}
	if isUserInputAnswerTranscript(evt.Message) || isParticipantControlRecord(*evt.Message) || im.IsAgentActivityMessage(*evt.Message) {
		return
	}

	room = h.participantDeliveryRoom(room, *evt.Message)
	if reason, ok, err := participantMessageReset(*evt.Message); err != nil {
		slog.Warn("parse new conversation command failed", "room_id", evt.RoomID, "message_id", evt.Message.ID, "error", err)
	} else if ok {
		missed := h.publishNewConversationParticipantEvent(context.Background(), room, *evt.Sender, *evt.Message, reason)
		h.reconnectMissedParticipantAgents(evt.Sender.ID, missed)
		return
	}
	missed := h.publishMessageParticipantEvent(room, *evt.Sender, *evt.Message)
	h.reconnectMissedParticipantAgents(evt.Sender.ID, missed)
}

func participantMessageReset(message im.Message) (string, bool, error) {
	if im.IsScionCommentNotice(message) {
		return "", false, nil
	}
	return newConversationCommandReason(message.Content)
}

func (h *Handler) participantDeliveryRoom(room im.Room, message im.Message) im.Room {
	if !room.UsesUnreadNotifications() && room.NotifyAllAgents && h.isAgentSender(message.SenderID) {
		room.NotifyAllAgents = false
	}
	return room
}

func isParticipantControlRecord(message im.Message) bool {
	csgclaw, ok := message.Metadata["csgclaw"].(map[string]any)
	if !ok {
		return false
	}
	if direct, _ := csgclaw["agent_session_stream_direct"].(bool); direct {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(fmt.Sprint(csgclaw["delivery_kind"])), "turn_stopped")
}

type participantBridgeTarget struct {
	bridgeID string
	aliases  []string
}

func newParticipantBridgeTarget(bridgeID string, aliases ...string) participantBridgeTarget {
	bridgeID = strings.TrimSpace(bridgeID)
	if bridgeID == "" {
		return participantBridgeTarget{}
	}
	seen := map[string]struct{}{bridgeID: {}}
	out := participantBridgeTarget{
		bridgeID: bridgeID,
		aliases:  []string{bridgeID},
	}
	for _, alias := range aliases {
		alias = strings.TrimSpace(alias)
		if alias == "" {
			continue
		}
		if _, ok := seen[alias]; ok {
			continue
		}
		seen[alias] = struct{}{}
		out.aliases = append(out.aliases, alias)
	}
	return out
}

func (t participantBridgeTarget) matches(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, alias := range t.aliases {
		if strings.TrimSpace(alias) == id {
			return true
		}
	}
	return false
}

func (h *Handler) publishMessageParticipantEvent(room im.Room, sender im.User, message im.Message) []string {
	var missed []string
	for _, target := range h.participantBridgeTargetsForRoom(room) {
		if !h.enqueueParticipantMessageEventForBridgeTarget(room, sender, message, target, "") {
			missed = append(missed, target.bridgeID)
		}
	}
	return missed
}

// shouldDeferParticipantMessage turns human input into an outbox row when the
// room has a binding worker. The later WouldNotify check falls back to normal
// delivery for group messages that address no agent.
func (h *Handler) shouldDeferParticipantMessage(req im.CreateMessageRequest) bool {
	if h == nil || h.participantBridge == nil || h.im == nil {
		return false
	}
	if h.isAgentSender(req.SenderID) {
		return false
	}
	// Slash commands change the conversation structure and must stay on the
	// normal path; they are not queueable chat turns.
	if strings.HasPrefix(strings.TrimSpace(req.Content), "/") {
		return false
	}
	room, ok := h.im.Room(req.RoomID)
	if !ok {
		return false
	}
	// An archived room is history nobody reads live. Holding a row invisible
	// there has no turn to wait for, so the message goes straight to history.
	if room.Archived {
		return false
	}
	// Unread-coalescing rooms (Scion, autonomous) route by inbox rather than by
	// one turn per message; a pending row is invisible to that model and would
	// never reach an agent. A room with several agents shares one outbox row
	// across them, and one participant dropping it would remove it for all.
	// Both stay on the queue path that predates the outbox.
	if room.UsesUnreadNotifications() || h.participant == nil {
		return false
	}
	var sole participantBridgeTarget
	agents := 0
	for _, target := range h.participantBridgeTargetsForRoom(room) {
		// Human members resolve to a placeholder target; only an agent can
		// receive the turn.
		if item, ok := h.participant.Get(participant.ChannelCSGClaw, target.bridgeID); !ok || !isCSGClawAgentParticipant(item) {
			continue
		}
		agents++
		sole = target
	}
	if agents != 1 {
		return false
	}
	threadRootID := ""
	if req.RelatesTo != nil {
		threadRootID = strings.TrimSpace(req.RelatesTo.EventID)
	}
	return h.participantTargetHasActiveWork(sole, req.RoomID, threadRootID) ||
		h.participantTargetHasQueuedWork(sole, req.RoomID, threadRootID)
}

// participantTargetHasActiveWork is the switch between a normal send and an
// outbox row. If the worker is idle in this conversation the message must go
// straight into room history; only a turn that is already running here should
// defer it. A lease the registry already dropped is not a running turn, so the
// message takes the normal path instead of waiting for a turn that may be gone.
func (h *Handler) participantTargetHasActiveWork(target participantBridgeTarget, roomID, threadRootID string) bool {
	reporter, ok := h.participantWork.(interface {
		ActiveWorkForParticipant(string) []apitypes.ParticipantWorkUpdate
	})
	if !ok || reporter == nil {
		return false
	}
	for _, id := range append([]string{target.bridgeID}, target.aliases...) {
		if strings.TrimSpace(id) == "" {
			continue
		}
		// Conversations run concurrently: a lease in another room or thread
		// says nothing about this one, and deferring on it would park a message
		// the worker is already free to start.
		if _, active := activeLeaseFor(reporter.ActiveWorkForParticipant(id), roomID, threadRootID); active {
			return true
		}
	}
	return false
}

// participantTargetHasQueuedWork covers the gap between two turns: an earlier
// outbox row may still be waiting even though no lease is active. New input must
// join that backlog rather than overtake it. Both checks are scoped to the room
// and thread: conversations run concurrently, and a backlog elsewhere says
// nothing about whether this message can go straight into history.
func (h *Handler) participantTargetHasQueuedWork(target participantBridgeTarget, roomID, threadRootID string) bool {
	if h == nil {
		return false
	}
	if h.participantBridge != nil {
		for _, id := range append([]string{target.bridgeID}, target.aliases...) {
			if h.participantBridge.HasBacklogFor(id, roomID, threadRootID) {
				return true
			}
		}
	}
	if h.channelQueue == nil {
		return false
	}
	for _, id := range append([]string{target.bridgeID}, target.aliases...) {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		items, err := h.channelQueue.SnapshotQueue(ctx, id, roomID, threadRootID)
		cancel()
		if err == nil && len(items) > 0 {
			return true
		}
	}
	return false
}

// enqueuePendingParticipantMessage queues an undelivered outbox message and
// installs the one transition that makes it visible: the run loop starting the
// turn. addressed reports whether an agent should receive it; enqueued reports
// whether a subscriber took the event right away. A false enqueued is accepted
// backpressure, not a rejection: the bridge buffers the event until a worker
// subscribes, so both callers answer 202 and keep the row.
func (h *Handler) enqueuePendingParticipantMessage(room im.Room, sender im.User, message im.Message) (bool, bool) {
	if h == nil || h.participantBridge == nil {
		return false, false
	}
	addressed := false
	enqueued := false
	for _, target := range h.participantBridgeTargetsForRoom(room) {
		if !h.participantBridge.WouldNotify(room, sender, message, target.bridgeID) {
			continue
		}
		addressed = true
		messageID := message.ID
		roomID := room.ID
		if h.enqueueParticipantMessageEventForBridgeTargetWithLifecycle(room, sender, message, target, "", func() error {
			return h.deliverPendingMessage(roomID, messageID)
		}, func() {
			// A dropped event whose message is being withdrawn, reset, or
			// deleted must not leave an invisible pending row behind.
			h.discardUnqueuedPendingMessage(roomID, messageID)
		}, func() {
			// Bridge overflow is backpressure, not invalidation. The shared
			// outbox row must stay usable for other participants, so make the
			// source message visible instead of deleting it. Keep this
			// synchronous: another participant may consume the same event
			// immediately, and its turn must not start against an invisible
			// source. Overflow is exceptional, so one disk write is cheaper
			// than an ordering race.
			_ = h.deliverPendingMessage(roomID, messageID)
		}) {
			enqueued = true
		}
	}
	return addressed, enqueued
}

// deliverPendingMessage is idempotent. Only the first participant that starts
// the turn flips the outbox row into room history and publishes it. It returns
// an error so the ingress worker can refuse to start the turn: starting it
// while the row is still pending would run an agent reply with no visible
// source message.
func (h *Handler) deliverPendingMessage(roomID, messageID string) error {
	if h == nil || h.im == nil {
		return nil
	}
	message, changed, err := h.im.MarkMessageDelivered(roomID, messageID)
	if err != nil {
		slog.Warn("deliver pending participant message failed", "room_id", roomID, "message_id", messageID, "error", err)
		return err
	}
	if !changed {
		return nil
	}
	h.publishMessageCreatedEvent(roomID, message.SenderID, message, true)
	h.publishThreadUpdated(roomID, message)
	return nil
}

// RestorePendingParticipantMessages rebuilds the process-local queue from
// persisted outbox rows after a restart. The queue itself is intentionally not
// persisted: only the message intent is durable, while the worker lease and
// active turn are not. Startup calls this once before the HTTP server accepts
// traffic, so every restored row is visible in the pending panel again.
func (h *Handler) RestorePendingParticipantMessages() {
	if h == nil || h.im == nil || h.participantBridge == nil {
		return
	}
	// Do not burn the once-only guard before the channel queue exists. Startup
	// normally wires the queue first, but a different embedding order must still
	// be able to restore the durable outbox later.
	if h.channelQueue == nil {
		slog.Warn("pending outbox rows were not restored because the channel queue is not configured")
		return
	}
	h.pendingRestoreOnce.Do(func() {
		pending := h.im.PendingOutboxMessages()
		if len(pending) == 0 {
			return
		}
		restored := 0
		delivered := 0
		for _, item := range pending {
			room, ok := h.im.Room(item.RoomID)
			if !ok {
				slog.Warn("pending outbox row belongs to a missing room",
					"room_id", item.RoomID, "message_id", item.Message.ID)
				continue
			}
			sender, ok := h.im.User(item.Message.SenderID)
			if !ok {
				// A removed sender must not leave an invisible row behind. Make it
				// visible; the normal participant routing below is skipped because
				// there is no sender identity to render.
				slog.Warn("pending outbox row has a missing sender; delivering it as history",
					"room_id", item.RoomID, "message_id", item.Message.ID, "sender_id", item.Message.SenderID)
				h.deliverPendingMessage(item.RoomID, item.Message.ID)
				delivered++
				continue
			}
			// addressed covers every agent that should receive the row; whether the
			// bridge buffered it (enqueued=false) or handed it to a subscriber only
			// changes how soon the turn starts, not whether the row is restored.
			addressed, _ := h.enqueuePendingParticipantMessage(room, sender, item.Message)
			if !addressed {
				h.deliverPendingMessage(item.RoomID, item.Message.ID)
				delivered++
				continue
			}
			restored++
		}
		slog.Info("restored pending outbox messages",
			"restored", restored, "delivered", delivered, "scanned", len(pending))
	})
}

func (h *Handler) enqueueParticipantMessageEventForBridgeID(room im.Room, sender im.User, message im.Message, bridgeID string, text string) bool {
	return h.enqueueParticipantMessageEventForBridgeTarget(room, sender, message, h.participantBridgeTargetForBridgeID(bridgeID), text)
}

func (h *Handler) enqueueParticipantMessageEventForBridgeTarget(room im.Room, sender im.User, message im.Message, target participantBridgeTarget, text string) bool {
	return h.enqueueParticipantMessageEventForBridgeTargetWithStart(room, sender, message, target, text, nil)
}

func (h *Handler) enqueueParticipantMessageEventForBridgeTargetWithStart(room im.Room, sender im.User, message im.Message, target participantBridgeTarget, text string, onStarted func() error) bool {
	return h.enqueueParticipantMessageEventForBridgeTargetWithLifecycle(room, sender, message, target, text, onStarted, nil, nil)
}

func (h *Handler) enqueueParticipantMessageEventForBridgeTargetWithLifecycle(room im.Room, sender im.User, message im.Message, target participantBridgeTarget, text string, onStarted func() error, onDropped func(), onOverflow func()) bool {
	if h == nil || h.participantBridge == nil || strings.TrimSpace(target.bridgeID) == "" {
		return true
	}
	if im.IsAgentActivityMessage(message) || isParticipantControlRecord(message) || isRelaySessionTranscript(room, message) {
		return true
	}
	feedback := room.IsOnDemand() && message.Event != nil && message.Event.Key == "task_feedback"
	taskID := ""
	if room.IsOnDemand() {
		if message.Event != nil && (feedback || message.Event.Key == "task_assigned") {
			if h.roomTaskSvc == nil {
				return true
			}
			var valid bool
			taskID, valid = h.roomTaskSvc.ResolveProjection(room.ID, message.ID, message.Event.Key, target.bridgeID)
			if !valid {
				return true
			}
		} else if selected := taskmeta.ID(message.Metadata); selected != "" {
			if h.roomTaskSvc == nil {
				return true
			}
			var valid bool
			taskID, valid = h.roomTaskSvc.ResolveMention(room.ID, selected, target.bridgeID)
			if !valid {
				return true
			}
		}
	}
	if target.matches(message.SenderID) && !feedback {
		return true
	}
	deliveryRoom := roomForParticipantBridgeTarget(room, target)
	deliveryMessage := messageForParticipantBridgeTarget(message, target)
	if room.IsOnDemand() {
		// Never accept a model-authored task/session identity. Dispatch was checked
		// above; reconstruct the identity from its durable event.
		metadata := make(map[string]any, len(deliveryMessage.Metadata)+1)
		for key, value := range deliveryMessage.Metadata {
			metadata[key] = value
		}
		attempt := 0
		if h.roomTaskSvc != nil && taskID != "" {
			if task, ok := h.roomTaskSvc.Get(room.ID, taskID); ok {
				attempt = task.Attempt
			}
		}
		deliveryMessage.Metadata = taskmeta.Set(metadata, taskID, attempt)
	}
	deliveryMessage.Attachments = h.materializeAttachmentsForParticipant(deliveryMessage.Attachments, deliveryRoom.ID, deliveryMessage.ID, target.bridgeID)
	deliveryRoom = h.materializeThreadContextAttachmentsForParticipant(deliveryRoom, deliveryMessage, target.bridgeID)
	if strings.TrimSpace(text) != "" {
		return h.participantBridge.EnqueueMessageEventWithText(deliveryRoom, sender, deliveryMessage, target.bridgeID, text)
	}
	if onStarted != nil || onDropped != nil || onOverflow != nil {
		return h.participantBridge.EnqueueMessageEventWithLifecycle(deliveryRoom, sender, deliveryMessage, target.bridgeID, onStarted, onDropped, onOverflow)
	}
	return h.participantBridge.EnqueueMessageEvent(deliveryRoom, sender, deliveryMessage, target.bridgeID)
}

func (h *Handler) materializeThreadContextAttachmentsForParticipant(room im.Room, message im.Message, bridgeID string) im.Room {
	if message.RelatesTo == nil || message.RelatesTo.RelType != im.RelationTypeThread {
		return room
	}
	rootID := strings.TrimSpace(message.RelatesTo.EventID)
	if rootID == "" {
		return room
	}
	out := room
	out.Threads = append([]im.ThreadState(nil), room.Threads...)
	for threadIndex := range out.Threads {
		if strings.TrimSpace(out.Threads[threadIndex].RootMessageID) != rootID {
			continue
		}
		out.Threads[threadIndex].Context = append([]im.Message(nil), out.Threads[threadIndex].Context...)
		for messageIndex := range out.Threads[threadIndex].Context {
			contextMessage := &out.Threads[threadIndex].Context[messageIndex]
			contextMessage.Attachments = h.materializeAttachmentsForParticipant(
				contextMessage.Attachments,
				room.ID,
				contextMessage.ID,
				bridgeID,
			)
		}
		break
	}
	return out
}

func (h *Handler) materializeAttachmentsForParticipant(attachments []im.MessageAttachment, roomID, messageID, bridgeID string) []im.MessageAttachment {
	if len(attachments) == 0 || h == nil || h.im == nil || h.svc == nil {
		return append([]im.MessageAttachment(nil), attachments...)
	}
	agentID := h.runtimeAgentIDForBridgeID(bridgeID)
	if strings.TrimSpace(agentID) == "" {
		return append([]im.MessageAttachment(nil), attachments...)
	}
	workspaceRoot, err := h.workspace.WorkspaceRootByID(agentID)
	if err != nil {
		slog.Warn("resolve attachment workspace failed", "agent_id", agentID, "participant_id", bridgeID, "error", err)
		return append([]im.MessageAttachment(nil), attachments...)
	}
	relativeDir := filepath.ToSlash(filepath.Join(".csgclaw", "attachments", roomID, messageID))
	out := make([]im.MessageAttachment, 0, len(attachments))
	for _, attachment := range attachments {
		materialized, err := h.im.MaterializeAttachment(attachment.ID, workspaceRoot, relativeDir)
		if err != nil {
			slog.Warn("materialize attachment failed", "attachment_id", attachment.ID, "agent_id", agentID, "error", err)
			out = append(out, attachment)
			continue
		}
		out = append(out, materialized)
	}
	return out
}

func (h *Handler) participantBridgeTargetsForRoom(room im.Room) []participantBridgeTarget {
	targets := make([]participantBridgeTarget, 0, len(room.Members))
	seen := make(map[string]struct{}, len(room.Members))
	for _, memberID := range room.Members {
		target := h.participantBridgeTargetForRoomMember(memberID)
		if strings.TrimSpace(target.bridgeID) == "" {
			continue
		}
		if _, ok := seen[target.bridgeID]; ok {
			continue
		}
		seen[target.bridgeID] = struct{}{}
		targets = append(targets, target)
	}
	return targets
}

func (h *Handler) participantBridgeTargetForRoomMember(memberID string) participantBridgeTarget {
	memberID = strings.TrimSpace(memberID)
	if memberID == "" {
		return participantBridgeTarget{}
	}
	if h != nil && h.participant != nil {
		if item, ok := h.participant.Get(participant.ChannelCSGClaw, memberID); ok && isCSGClawAgentParticipant(item) {
			return participantBridgeTargetForParticipant(item, memberID)
		}
		for _, item := range h.participant.List(participant.ListOptions{Channel: participant.ChannelCSGClaw}) {
			if !isCSGClawAgentParticipant(item) || !participantMatchesIdentity(item, memberID) {
				continue
			}
			return participantBridgeTargetForParticipant(item, memberID)
		}
	}
	return newParticipantBridgeTarget(csgclawParticipantIDFromAny(memberID), participantIdentityAliases(memberID)...)
}

func (h *Handler) participantBridgeTargetForBridgeID(bridgeID string) participantBridgeTarget {
	bridgeID = strings.TrimSpace(bridgeID)
	if bridgeID == "" {
		return participantBridgeTarget{}
	}
	if h != nil && h.participant != nil {
		if item, ok := h.participant.Get(participant.ChannelCSGClaw, bridgeID); ok && isCSGClawAgentParticipant(item) {
			return participantBridgeTargetForParticipant(item, bridgeID)
		}
		for _, item := range h.participant.List(participant.ListOptions{Channel: participant.ChannelCSGClaw}) {
			if !isCSGClawAgentParticipant(item) || !participantMatchesIdentity(item, bridgeID) {
				continue
			}
			return participantBridgeTargetForParticipant(item, bridgeID)
		}
	}
	if bridgeID == agent.ManagerParticipantID {
		return newParticipantBridgeTarget(agent.ManagerParticipantID, agent.ManagerUserID)
	}
	return newParticipantBridgeTarget(csgclawParticipantIDFromAny(bridgeID), participantIdentityAliases(bridgeID)...)
}

func participantBridgeTargetForParticipant(item apitypes.Participant, aliases ...string) participantBridgeTarget {
	allAliases := []string{item.ID, item.ChannelUserRef, item.AgentID}
	allAliases = append(allAliases, aliases...)
	return newParticipantBridgeTarget(item.ID, allAliases...)
}

func isCSGClawAgentParticipant(item apitypes.Participant) bool {
	return strings.TrimSpace(item.ID) != "" &&
		strings.EqualFold(strings.TrimSpace(item.Channel), participant.ChannelCSGClaw) &&
		strings.EqualFold(strings.TrimSpace(item.Type), participant.TypeAgent)
}

func participantMatchesIdentity(item apitypes.Participant, id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	if strings.TrimSpace(item.ID) == id ||
		strings.TrimSpace(item.ChannelUserRef) == id ||
		strings.TrimSpace(item.AgentID) == id {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(item.Channel), participant.ChannelCSGClaw) {
		return false
	}
	idAliases := participantIdentityAliasSet(id)
	for _, value := range []string{item.ID, item.ChannelUserRef, item.AgentID} {
		for _, alias := range participantIdentityAliases(value) {
			if _, ok := idAliases[alias]; ok {
				return true
			}
		}
	}
	return false
}

func participantIdentityAliasSet(id string) map[string]struct{} {
	aliases := participantIdentityAliases(id)
	out := make(map[string]struct{}, len(aliases))
	for _, alias := range aliases {
		out[alias] = struct{}{}
	}
	return out
}

func participantIdentityAliases(id string) []string {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	suffix := localIdentitySuffix(id)
	if suffix == "" {
		return []string{id}
	}
	aliases := []string{
		"pt-" + suffix,
		"user-" + suffix,
		agent.AgentIDPrefix + suffix,
		"u-" + suffix,
		suffix,
		id,
	}
	if suffix == "admin" {
		aliases = append(aliases, "admin", "u-admin")
	}
	if suffix == "manager" {
		aliases = append(aliases, "manager", "u-manager", agent.ManagerUserID, agent.ManagerParticipantID, im.ManagerUserID)
	}
	return compactParticipantAliases(aliases)
}

func compactParticipantAliases(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func roomForParticipantBridgeTarget(room im.Room, target participantBridgeTarget) im.Room {
	if strings.TrimSpace(target.bridgeID) == "" {
		return room
	}
	out := room
	if target.matches(out.ManagerID) {
		out.ManagerID = target.bridgeID
	}
	if target.matches(out.CoordinatorID) {
		out.CoordinatorID = target.bridgeID
	}
	out.Members = make([]string, 0, len(room.Members))
	seen := make(map[string]struct{}, len(room.Members))
	for _, memberID := range room.Members {
		deliveryID := strings.TrimSpace(memberID)
		if target.matches(deliveryID) {
			deliveryID = target.bridgeID
		}
		if deliveryID == "" {
			continue
		}
		if _, ok := seen[deliveryID]; ok {
			continue
		}
		seen[deliveryID] = struct{}{}
		out.Members = append(out.Members, deliveryID)
	}
	return out
}

func messageForParticipantBridgeTarget(message im.Message, target participantBridgeTarget) im.Message {
	if strings.TrimSpace(target.bridgeID) == "" || len(target.aliases) == 0 {
		return message
	}
	out := message
	if len(message.Mentions) > 0 {
		out.Mentions = append([]im.Mention(nil), message.Mentions...)
		for idx := range out.Mentions {
			if target.matches(out.Mentions[idx].ID) {
				out.Mentions[idx].ID = target.bridgeID
			}
		}
	}
	out.Content = contentForParticipantBridgeTarget(message.Content, target)
	return out
}

func contentForParticipantBridgeTarget(content string, target participantBridgeTarget) string {
	if content == "" {
		return content
	}
	for _, alias := range target.aliases {
		alias = strings.TrimSpace(alias)
		if alias == "" || alias == target.bridgeID {
			continue
		}
		content = strings.ReplaceAll(content, fmt.Sprintf(`<at user_id="%s">`, alias), fmt.Sprintf(`<at user_id="%s">`, target.bridgeID))
	}
	return content
}

func (h *Handler) handleParticipantEventsStream(w http.ResponseWriter, r *http.Request, participantID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	events, cancel := h.participantBridge.Subscribe(participantID)
	defer func() {
		cancel()
		h.requeueBufferedParticipantEvents(participantID, events)
	}()
	var controls <-chan worklease.ControlEvent
	var cancelControls func()
	if h.workControlBus != nil {
		controls, cancelControls = h.workControlBus.Subscribe(participantID)
		defer cancelControls()
	}
	controller := http.NewResponseController(w)

	if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
		return
	}
	if err := flushParticipantSSE(controller, flusher); err != nil {
		return
	}
	h.replayRecentParticipantMessages(participantID, r.Header.Get("Last-Event-ID"))
	heartbeat := time.NewTicker(participantHeartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.eventStreamShutdown:
			return
		case <-heartbeat.C:
			if err := writeParticipantSSEComment(w, controller, flusher, "heartbeat"); err != nil {
				return
			}
		case evt, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if err := writeParticipantSSEEvent(w, controller, flusher, evt); err != nil {
				h.participantBridge.Requeue(participantID, evt)
				return
			}
			h.participantBridge.Ack(participantID, evt.MessageID)
		case control, ok := <-controls:
			if !ok {
				controls = nil
				continue
			}
			if err := writeParticipantWorkControlSSEEvent(w, controller, flusher, control); err != nil {
				return
			}
		}
	}
}

func writeParticipantSSEEvent(w http.ResponseWriter, controller *http.ResponseController, fallback http.Flusher, evt im.ParticipantEvent) error {
	data, err := evt.MarshalJSONLine()
	if err != nil {
		return err
	}
	if id := participantSSEID(evt.MessageID); id != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", data); err != nil {
		return err
	}
	return flushParticipantSSE(controller, fallback)
}

func writeParticipantWorkControlSSEEvent(
	w http.ResponseWriter,
	controller *http.ResponseController,
	fallback http.Flusher,
	event worklease.ControlEvent,
) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(
		w,
		"event: %s\ndata: %s\n\n",
		worklease.ControlEventTypeParticipantWorkStopRequested,
		data,
	); err != nil {
		return err
	}
	return flushParticipantSSE(controller, fallback)
}

func writeParticipantSSEComment(w http.ResponseWriter, controller *http.ResponseController, fallback http.Flusher, comment string) error {
	if _, err := fmt.Fprintf(w, ": %s\n\n", comment); err != nil {
		return err
	}
	return flushParticipantSSE(controller, fallback)
}

func flushParticipantSSE(controller *http.ResponseController, fallback http.Flusher) error {
	if controller != nil {
		if err := controller.Flush(); err == nil {
			return nil
		} else if !errors.Is(err, http.ErrNotSupported) {
			return err
		}
	}
	if fallback == nil {
		return nil
	}
	fallback.Flush()
	return nil
}

func (h *Handler) requeueBufferedParticipantEvents(participantID string, events <-chan im.ParticipantEvent) {
	if h == nil || h.participantBridge == nil {
		return
	}
	for evt := range events {
		h.participantBridge.Requeue(participantID, evt)
	}
}

func (h *Handler) replayRecentParticipantMessages(participantID, lastEventID string) {
	if h == nil || h.im == nil || h.participantBridge == nil {
		return
	}
	rooms := h.im.ListRoomsWithOptions(im.ListMessagesOptions{IncludeThreadReplies: true})
	cutoff := time.Now().UTC().Add(-participantReplayWindow)
	replayAfter, hasReplayCursor := replayCursor(rooms, lastEventID)
	for _, room := range rooms {
		scion := room.IsScion()
		for idx, message := range room.Messages {
			if !message.CreatedAt.IsZero() && message.CreatedAt.Before(cutoff) {
				continue
			}
			if hasReplayCursor && isAtOrBeforeReplayCursor(message, lastEventID, replayAfter) {
				continue
			}
			if isRelaySessionTranscript(room, message) || (!scion && h.isAgentSender(message.SenderID)) {
				continue
			}
			if !scion && h.hasLaterMessageFromBridgeTarget(room, room.Messages[idx+1:], participantID) {
				continue
			}
			sender, ok := h.im.User(message.SenderID)
			if !ok {
				continue
			}
			if reason, ok, err := participantMessageReset(message); err != nil {
				slog.Warn("parse new conversation command failed", "participant_id", participantID, "message_id", message.ID, "error", err)
				h.enqueueParticipantMessageEventForBridgeID(room, sender, message, participantID, "")
				continue
			} else if ok {
				missed := h.publishNewConversationParticipantEvent(context.Background(), room, sender, message, reason)
				h.reconnectMissedParticipantAgents(sender.ID, missed)
				continue
			}
			// Route replay through the bridge so the stable message ID remains the
			// dedupe key for events already delivered live or drained from pending.
			h.enqueueParticipantMessageEventForBridgeID(room, sender, message, participantID, "")
		}
	}
}

func (h *Handler) hasLaterMessageFromBridgeTarget(room im.Room, messages []im.Message, bridgeID string) bool {
	target := h.participantBridgeTargetForBridgeID(bridgeID)
	for _, message := range messages {
		if !isRelaySessionTranscript(room, message) && target.matches(message.SenderID) {
			return true
		}
	}
	return false
}

func replayCursor(rooms []im.Room, lastEventID string) (time.Time, bool) {
	lastEventID = strings.TrimSpace(lastEventID)
	if lastEventID == "" {
		return time.Time{}, false
	}
	for _, room := range rooms {
		for _, message := range room.Messages {
			if message.ID == lastEventID {
				return message.CreatedAt, true
			}
		}
	}
	return time.Time{}, false
}

func isAtOrBeforeReplayCursor(message im.Message, lastEventID string, replayAfter time.Time) bool {
	if message.ID == strings.TrimSpace(lastEventID) {
		return true
	}
	if replayAfter.IsZero() || message.CreatedAt.IsZero() {
		return false
	}
	return !message.CreatedAt.After(replayAfter)
}

func participantSSEID(messageID string) string {
	messageID = strings.TrimSpace(messageID)
	messageID = strings.ReplaceAll(messageID, "\r", "")
	messageID = strings.ReplaceAll(messageID, "\n", "")
	return messageID
}

func (h *Handler) reconnectMissedParticipantAgents(senderID string, participantIDs []string) {
	engine := h.agentAdministrationEngine()
	if engine == nil || h.isAgentSender(senderID) || len(participantIDs) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(participantIDs))
	for _, participantID := range participantIDs {
		agentID := h.runtimeAgentIDForBridgeID(participantID)
		if agentID == "" {
			continue
		}
		if _, ok := seen[agentID]; ok {
			continue
		}
		seen[agentID] = struct{}{}
		if _, err := engine.Agents().Get(context.Background(), agentID, agentengine.AgentGetOptions{}); err != nil {
			continue
		}
		go h.recoverMissedParticipantDelivery(engine, agentID)
	}
}

func (h *Handler) recoverMissedParticipantDelivery(engine agentengine.Interface, participantID string) {
	if h == nil || engine == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	view, err := engine.Agents().Get(ctx, participantID, agentengine.AgentGetOptions{ProbeRuntime: true})
	if err != nil {
		slog.Warn("participant delivery recovery failed", "agent_id", participantID, "error", err)
		return
	}
	if err := h.applyParticipantDeliveryRecoveryPolicy(ctx, engine, view); err != nil {
		slog.Warn("participant delivery recovery failed", "agent_id", participantID, "runtime_kind", view.Status.RuntimeKind, "state", view.Status.State, "error", err)
	}
}

func (h *Handler) applyParticipantDeliveryRecoveryPolicy(ctx context.Context, engine agentengine.Interface, view agentengine.Agent) error {
	if h == nil || engine == nil {
		return nil
	}
	agents := engine.Agents()
	switch agentruntime.State(view.Status.State) {
	case agentruntime.StateCreated, agentruntime.StateStopped, agentruntime.StateExited, agentruntime.StateFailed:
		view.Spec.DesiredState = agentengine.AgentDesiredStateRunning
		_, err := agents.Update(ctx, view.ID, agentengine.AgentUpdateRequest{Spec: view.Spec, FieldMask: []string{"desired_state"}, ResourceVersion: view.ResourceVersion})
		return err
	case agentruntime.StateRunning:
		view.Spec.DesiredState = agentengine.AgentDesiredStateRunning
		_, err := agents.Update(ctx, view.ID, agentengine.AgentUpdateRequest{Spec: view.Spec, FieldMask: []string{"desired_state"}, ResourceVersion: view.ResourceVersion})
		return err
	case "", agentruntime.StateUnknown:
		fallthrough
	default:
		_, err := agents.Recreate(ctx, view.ID, agentengine.AgentRecreateOptions{})
		return err
	}
}

func (h *Handler) isAgentSender(senderID string) bool {
	engine := h.agentAdministrationEngine()
	if engine == nil {
		return false
	}
	_, err := engine.Agents().Get(context.Background(), h.runtimeAgentIDForBridgeID(senderID), agentengine.AgentGetOptions{})
	return err == nil
}

func (h *Handler) agentAdministrationEngine() agentengine.Interface {
	if h == nil {
		return nil
	}
	return h.agentEngine
}

func (h *Handler) runtimeAgentIDForBridgeID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if id == agent.ManagerParticipantID {
		return agent.ManagerUserID
	}
	if h != nil && h.participant != nil {
		if item, ok := h.participant.Get(participant.ChannelCSGClaw, id); ok {
			if agentID := strings.TrimSpace(item.AgentID); agentID != "" {
				return agentID
			}
		}
	}
	switch csgclawParticipantIDFromAny(id) {
	case "", "pt-admin":
		return ""
	case agent.ManagerParticipantID:
		return agent.ManagerUserID
	default:
		return workerAgentIDFromUserID(id)
	}
}

func hasLaterMessageFrom(messages []im.Message, senderID string) bool {
	senderID = strings.TrimSpace(senderID)
	if senderID == "" {
		return false
	}
	for _, message := range messages {
		if message.SenderID == senderID {
			return true
		}
	}
	return false
}

func (h *Handler) handleParticipantSendMessage(w http.ResponseWriter, r *http.Request, participantID string) {
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}
	defer cleanupMessagePayload(r)
	req, err := parseParticipantSendMessageHTTP(w, r)
	if err != nil {
		writeMessagePayloadError(w, err)
		return
	}
	roomID := req.ResolvedRoomID()
	text := req.ResolvedText()
	threadRootID := req.ResolvedThreadRootID()
	messageID := strings.TrimSpace(req.MessageID)
	clearActivityTurn := false

	if strings.TrimSpace(threadRootID) == "" {
		if isParticipantActivityThreadMessage(text) {
			clearActivityTurn = true
		} else if rootID, ok := h.participantActivityTurnRoot(roomID, participantID); ok {
			messageID = rootID
			clearActivityTurn = true
		}
	}

	message, err := h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID:       roomID,
		SenderID:     participantID,
		Content:      text,
		MessageID:    messageID,
		ThreadRootID: threadRootID,
		Metadata:     req.Metadata,
		Attachments:  req.Attachments,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if clearActivityTurn {
		h.clearParticipantActivityTurnRoot(roomID, participantID)
	}
	h.publishMessageCreated(roomID, participantID, message)
	h.publishThreadUpdated(roomID, message)
	writeJSON(w, http.StatusOK, map[string]string{"message_id": message.ID})
}

func (h *Handler) ensureParticipantActivityTurnRoot(roomID, participantID string) (string, error) {
	if rootID, ok := h.participantActivityTurnRoot(roomID, participantID); ok {
		h.setParticipantActivityTurnRoot(roomID, participantID, rootID)
		return rootID, nil
	}
	message, err := h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID:   roomID,
		SenderID: participantID,
		Content:  participantActivityTurnPlaceholderText,
	})
	if err != nil {
		return "", err
	}
	rootID := strings.TrimSpace(message.ID)
	if rootID == "" {
		return "", fmt.Errorf("create participant activity turn root: empty message id")
	}
	h.setParticipantActivityTurnRoot(roomID, participantID, rootID)
	h.publishMessageCreated(roomID, participantID, message)
	return rootID, nil
}

func (h *Handler) participantActivityTurnRoot(roomID, participantID string) (string, bool) {
	key := participantActivityTurnKey(roomID, participantID)
	if key == "" {
		return "", false
	}

	now := time.Now()
	h.participantActivityTurnsMu.Lock()
	defer h.participantActivityTurnsMu.Unlock()

	turn, ok := h.participantActivityTurns[key]
	if !ok || strings.TrimSpace(turn.rootMessageID) == "" {
		return "", false
	}
	if now.Sub(turn.updatedAt) > participantActivityTurnTTL {
		delete(h.participantActivityTurns, key)
		return "", false
	}
	return turn.rootMessageID, true
}

func (h *Handler) setParticipantActivityTurnRoot(roomID, participantID, rootMessageID string) {
	key := participantActivityTurnKey(roomID, participantID)
	rootMessageID = strings.TrimSpace(rootMessageID)
	if key == "" || rootMessageID == "" {
		return
	}

	h.participantActivityTurnsMu.Lock()
	defer h.participantActivityTurnsMu.Unlock()
	if h.participantActivityTurns == nil {
		h.participantActivityTurns = make(map[string]participantActivityTurn)
	}
	h.participantActivityTurns[key] = participantActivityTurn{
		rootMessageID: rootMessageID,
		updatedAt:     time.Now(),
	}
}

func (h *Handler) clearParticipantActivityTurnRoot(roomID, participantID string) {
	key := participantActivityTurnKey(roomID, participantID)
	if key == "" {
		return
	}

	h.participantActivityTurnsMu.Lock()
	defer h.participantActivityTurnsMu.Unlock()
	delete(h.participantActivityTurns, key)
}

func participantActivityTurnKey(roomID, participantID string) string {
	roomID = strings.TrimSpace(roomID)
	participantID = strings.TrimSpace(participantID)
	if roomID == "" || participantID == "" {
		return ""
	}
	return roomID + "\x00" + participantID
}

func isParticipantActivityThreadMessage(content string) bool {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "🔧 ") {
		return true
	}
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var payload struct {
		Type    string `json:"type"`
		Content struct {
			MsgType string `json:"msgtype"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return false
	}
	return payload.Type == participantAgentActivityType &&
		(payload.Content.MsgType == participantAgentToolMsgType || payload.Content.MsgType == participantAgentActionMsgType)
}
