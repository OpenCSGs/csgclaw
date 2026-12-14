package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/worklease"
)

const (
	participantQueueStopWait      = 10 * time.Second
	participantQueueCleanupWindow = 5 * time.Second
)

// participantQueueWorkController is the registry surface send-now needs: the
// stop request plus the active leases to pick the exact turn.
type participantQueueWorkController interface {
	worklease.ParticipantWorkController
	ActiveWorkForParticipant(string) []apitypes.ParticipantWorkUpdate
}

func (h *Handler) getParticipantQueue(w http.ResponseWriter, r *http.Request) {
	if !h.participantQueueChannel(w, r) {
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	roomID := strings.TrimSpace(r.URL.Query().Get("room_id"))
	threadRootID := strings.TrimSpace(r.URL.Query().Get("thread_root_id"))
	if participantID == "" || roomID == "" {
		http.Error(w, "participant id and room id are required", http.StatusBadRequest)
		return
	}
	if !h.authorizeParticipantQueueRoom(w, participantID, roomID) {
		return
	}
	if h.channelQueue == nil {
		http.Error(w, "participant queue is not configured", http.StatusServiceUnavailable)
		return
	}
	items, err := h.channelQueue.SnapshotQueue(r.Context(), participantID, roomID, threadRootID)
	if err != nil {
		h.writeParticipantQueueError(w, err)
		return
	}
	out := make([]apitypes.ParticipantQueueItem, 0, len(items))
	for _, item := range items {
		if item.RoomID != roomID || item.ThreadRootID != threadRootID {
			continue
		}
		if !h.participantQueueItemOwnedByCurrentUser(item) {
			continue
		}
		// The panel lists only work the agent has not received. Once the message
		// is in room history it is delivered, so listing it as 待发送 would claim
		// an unsent message the user can see in the transcript.
		if h.im != nil && h.im.MessageIsPublished(item.RoomID, item.ID) {
			continue
		}
		out = append(out, participantQueueItem(item))
	}
	writeJSON(w, http.StatusOK, apitypes.ParticipantQueueSnapshot{
		ParticipantID: participantID,
		Items:         out,
	})
}

func (h *Handler) withdrawParticipantQueueItem(w http.ResponseWriter, r *http.Request) {
	h.mutateParticipantQueueMessage(w, r, "withdrawn", true)
}

func (h *Handler) deleteParticipantQueueItem(w http.ResponseWriter, r *http.Request) {
	h.mutateParticipantQueueMessage(w, r, "deleted", false)
}

func (h *Handler) sendParticipantQueueItemNow(w http.ResponseWriter, r *http.Request) {
	if !h.participantQueueChannel(w, r) {
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	messageID := strings.TrimSpace(chi.URLParam(r, "message_id"))
	roomID := strings.TrimSpace(r.URL.Query().Get("room_id"))
	threadRootID := strings.TrimSpace(r.URL.Query().Get("thread_root_id"))
	if participantID == "" || messageID == "" || roomID == "" {
		http.Error(w, "invalid participant, room or message id", http.StatusBadRequest)
		return
	}
	if !h.authorizeParticipantQueueRoom(w, participantID, roomID) {
		return
	}
	controller, ok := h.participantWork.(participantQueueWorkController)
	if !ok || h.workBus == nil {
		http.Error(w, "participant work control is not configured", http.StatusServiceUnavailable)
		return
	}
	if h.channelQueue == nil {
		http.Error(w, "participant queue is not configured", http.StatusServiceUnavailable)
		return
	}
	item, err := h.channelQueue.ReserveQueueItem(r.Context(), participantID, roomID, threadRootID, messageID)
	if err != nil {
		h.writeParticipantQueueError(w, err)
		return
	}
	if !h.participantQueueItemOwnedByCurrentUser(item) {
		h.cancelParticipantQueueReservation(participantID, messageID)
		http.Error(w, "message_not_sender", http.StatusForbidden)
		return
	}
	// Promoting a delivered row would deliver it twice: the message already
	// reached the room, so "send now" has nothing left to send. Only an
	// undelivered outbox row can be promoted.
	if h.im != nil && !h.im.MessageIsPending(item.RoomID, messageID) {
		h.cancelParticipantQueueReservation(participantID, messageID)
		h.writeParticipantQueueError(w, im.ErrMessageNotPending)
		return
	}
	lease, found := activeLeaseFor(controller.ActiveWorkForParticipant(participantID), item.RoomID, item.ThreadRootID)
	if !found {
		h.promoteParticipantQueueItem(w, r, participantID, messageID, item)
		return
	}
	if !participantQueueHasCapability(lease.Capabilities, apitypes.ParticipantWorkCapabilityTurnStopV1) {
		h.cancelParticipantQueueReservation(participantID, messageID)
		http.Error(w, "runtime does not support stopping the running turn", http.StatusConflict)
		return
	}

	events, cancelEvents := h.workBus.Subscribe()
	defer cancelEvents()
	stopCtx, cancelStop := context.WithTimeout(r.Context(), participantQueueStopWait)
	defer cancelStop()
	_, err = controller.RequestStop(stopCtx, participantID, apitypes.ParticipantWorkStopRequest{
		RoomID:    item.RoomID,
		LeaseID:   lease.LeaseID,
		RequestID: lease.RequestID,
	})
	if err != nil {
		if errors.Is(err, worklease.ErrLeaseNotFound) || errors.Is(err, worklease.ErrClosed) {
			h.promoteParticipantQueueItem(w, r, participantID, messageID, item)
			return
		}
		if errors.Is(err, worklease.ErrTurnControlTimedOut) || errors.Is(err, context.DeadlineExceeded) {
			// A timed-out stop can still have taken effect. Reconcile against the
			// registry before telling the user it failed: if the lease is gone,
			// promoting is safe and avoids a false 504.
			if !participantQueueLeaseActive(controller, participantID, lease.LeaseID, item.RoomID, item.ThreadRootID) {
				h.promoteParticipantQueueItem(w, r, participantID, messageID, item)
				return
			}
		}
		h.cancelParticipantQueueReservation(participantID, messageID)
		switch {
		case errors.Is(err, worklease.ErrConflict):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, worklease.ErrTurnControlTimedOut), errors.Is(err, context.DeadlineExceeded):
			http.Error(w, err.Error(), http.StatusGatewayTimeout)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	if !waitTurnStopped(stopCtx, events, lease.LeaseID) {
		// The idle event can be missed while the turn ends for another reason.
		// Check the authoritative registry once more instead of returning 504
		// when the lease is already gone.
		if !participantQueueLeaseActive(controller, participantID, lease.LeaseID, item.RoomID, item.ThreadRootID) {
			h.promoteParticipantQueueItem(w, r, participantID, messageID, item)
			return
		}
		h.cancelParticipantQueueReservation(participantID, messageID)
		http.Error(w, "running turn did not confirm stop", http.StatusGatewayTimeout)
		return
	}
	h.promoteParticipantQueueItem(w, r, participantID, messageID, item)
}

func (h *Handler) promoteParticipantQueueItem(w http.ResponseWriter, r *http.Request, participantID, messageID string, item channel.QueueItem) {
	if err := h.channelQueue.PromoteQueueItem(r.Context(), participantID, messageID); err != nil {
		h.cancelParticipantQueueReservation(participantID, messageID)
		h.writeParticipantQueueError(w, err)
		return
	}
	item.State = channel.QueueItemStatePromoting
	writeJSON(w, http.StatusAccepted, apitypes.ParticipantQueueWithdrawResponse{Item: participantQueueItem(item)})
}

// mutateParticipantQueueMessage reserves the queued item, deletes its room
// message, then commits the queue removal. A failed deletion releases the
// reservation so the message stays queued and dispatchable.
func (h *Handler) mutateParticipantQueueMessage(w http.ResponseWriter, r *http.Request, outcome string, returnItem bool) {
	if !h.participantQueueChannel(w, r) {
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	messageID := strings.TrimSpace(chi.URLParam(r, "message_id"))
	roomID := strings.TrimSpace(r.URL.Query().Get("room_id"))
	threadRootID := strings.TrimSpace(r.URL.Query().Get("thread_root_id"))
	if participantID == "" || messageID == "" || roomID == "" {
		http.Error(w, "invalid participant, room or message id", http.StatusBadRequest)
		return
	}
	if !h.authorizeParticipantQueueRoom(w, participantID, roomID) {
		return
	}
	if h.channelQueue == nil {
		http.Error(w, "participant queue is not configured", http.StatusServiceUnavailable)
		return
	}
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}
	item, err := h.channelQueue.ReserveQueueItem(r.Context(), participantID, roomID, threadRootID, messageID)
	if err != nil {
		h.writeParticipantQueueError(w, err)
		return
	}
	if !h.participantQueueItemOwnedByCurrentUser(item) {
		h.cancelParticipantQueueReservation(participantID, messageID)
		http.Error(w, "message_not_sender", http.StatusForbidden)
		return
	}
	// Only an undelivered outbox row may be withdrawn. A message that is already
	// published is ordinary room history that every addressee can see, so
	// deleting it from one worker's queue row would drop someone else's delivery.
	// The pending check and the delete happen under one lock inside the IM
	// service, so a message published between the reservation and this call is
	// still refused instead of deleted.
	if _, err := h.im.DeletePendingMessage(item.RoomID, messageID); err != nil && !errors.Is(err, im.ErrMessageNotFound) {
		h.cancelParticipantQueueReservation(participantID, messageID)
		h.writeParticipantQueueError(w, err)
		return
	}
	h.commitParticipantQueueReservation(participantID, messageID, outcome)
	if !returnItem {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, apitypes.ParticipantQueueWithdrawResponse{Item: participantQueueItem(item)})
}

func (h *Handler) commitParticipantQueueReservation(participantID, messageID, outcome string) {
	ctx, cancel := context.WithTimeout(context.Background(), participantQueueCleanupWindow)
	defer cancel()
	if err := h.channelQueue.CommitQueueWithdraw(ctx, participantID, messageID, outcome); err != nil {
		// The room message is already gone. Reporting an error would invite a
		// retry that cannot find the message; log and retry in the background so
		// a transiently blocked run loop cannot leave the item held forever.
		slog.Warn("commit participant queue withdrawal failed; retrying",
			"participant_id", participantID, "message_id", messageID, "outcome", outcome, "error", err)
		go h.retryCommitParticipantQueueReservation(participantID, messageID, outcome)
	}
}

func (h *Handler) retryCommitParticipantQueueReservation(participantID, messageID, outcome string) {
	delay := participantQueueCleanupWindow
	for attempt := 0; attempt < 3; attempt++ {
		time.Sleep(delay)
		ctx, cancel := context.WithTimeout(context.Background(), participantQueueCleanupWindow)
		err := h.channelQueue.CommitQueueWithdraw(ctx, participantID, messageID, outcome)
		cancel()
		if err == nil {
			return
		}
		slog.Warn("retry commit participant queue withdrawal failed",
			"participant_id", participantID, "message_id", messageID, "outcome", outcome, "attempt", attempt+1, "error", err)
		if delay < 20*time.Second {
			delay *= 2
		}
	}
}

func (h *Handler) cancelParticipantQueueReservation(participantID, messageID string) {
	ctx, cancel := context.WithTimeout(context.Background(), participantQueueCleanupWindow)
	defer cancel()
	if err := h.channelQueue.CancelQueueWithdraw(ctx, participantID, messageID); err != nil {
		slog.Warn("cancel participant queue reservation failed",
			"participant_id", participantID, "message_id", messageID, "error", err)
	}
}

func (h *Handler) participantQueueChannel(w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(chi.URLParam(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return false
	}
	return true
}

func (h *Handler) authorizeParticipantQueueRoom(w http.ResponseWriter, participantID, roomID string) bool {
	if h.im == nil || h.participant == nil {
		http.Error(w, "participant queue is not configured", http.StatusServiceUnavailable)
		return false
	}
	room, ok := h.im.Room(roomID)
	if !ok {
		http.Error(w, "room not found", http.StatusNotFound)
		return false
	}
	item, ok := h.participant.Get(participant.ChannelCSGClaw, participantID)
	if !ok {
		http.Error(w, "participant not found", http.StatusNotFound)
		return false
	}
	if !queueRoomHasMember(room.Members, item.ChannelUserRef) &&
		!queueRoomHasMember(room.Members, item.UserID) &&
		!queueRoomHasMember(room.Members, item.AgentID) &&
		!queueRoomHasMember(room.Members, participantID) {
		http.Error(w, "participant is not a member of this room", http.StatusForbidden)
		return false
	}
	return true
}

func queueRoomHasMember(members []string, id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, member := range members {
		if strings.TrimSpace(member) == id {
			return true
		}
	}
	return false
}

// participantQueueItemOwnedByCurrentUser keeps another room member's queued
// message out of this browser's panel. Queue actions are sender-scoped, so
// showing a row whose buttons can only return 403 is worse than hiding it.
func (h *Handler) participantQueueItemOwnedByCurrentUser(item channel.QueueItem) bool {
	if h.im == nil {
		return false
	}
	current := strings.TrimSpace(h.im.ResolveUserID(h.im.CurrentUserID()))
	sender := strings.TrimSpace(item.SenderID)
	if current == "" || sender == "" {
		// Older events may not carry a sender; DeleteMessage still enforces
		// ownership for mutations, so do not hide them here.
		return true
	}
	return strings.TrimSpace(h.im.ResolveUserID(sender)) == current
}

func participantQueueItem(item channel.QueueItem) apitypes.ParticipantQueueItem {
	state := item.State
	if state == "" {
		state = channel.QueueItemStateQueued
	}
	return apitypes.ParticipantQueueItem{
		ID:                item.ID,
		RoomID:            item.RoomID,
		ThreadRootID:      item.ThreadRootID,
		SenderID:          item.SenderID,
		Locale:            item.Locale,
		Text:              item.Text,
		State:             state,
		ReadOnly:          item.ReadOnly,
		Attachments:       item.Attachments,
		Mentions:          item.Mentions,
		ResourceSelection: item.ResourceSelection.Clone(),
		CreatedAt:         item.CreatedAt,
		StartedAt:         item.StartedAt,
	}
}

func activeLeaseFor(work []apitypes.ParticipantWorkUpdate, roomID, threadRootID string) (apitypes.ParticipantWorkUpdate, bool) {
	roomID = strings.TrimSpace(roomID)
	threadRootID = strings.TrimSpace(threadRootID)
	for _, item := range work {
		if strings.TrimSpace(item.RoomID) == roomID && strings.TrimSpace(item.ThreadRootID) == threadRootID {
			return item, true
		}
	}
	return apitypes.ParticipantWorkUpdate{}, false
}

func participantQueueLeaseActive(controller participantQueueWorkController, participantID, leaseID, roomID, threadRootID string) bool {
	current, found := activeLeaseFor(controller.ActiveWorkForParticipant(participantID), roomID, threadRootID)
	return found && strings.TrimSpace(current.LeaseID) == strings.TrimSpace(leaseID)
}

func participantQueueHasCapability(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// waitTurnStopped waits for the registry to publish the terminal idle update
// for this lease. A natural completion after the stop request is also safe to
// promote: there is no running turn left to collide with.
func waitTurnStopped(ctx context.Context, events <-chan worklease.Event, leaseID string) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case event, open := <-events:
			if !open {
				return false
			}
			if event.Work.LeaseID != leaseID || event.Work.State != apitypes.ParticipantWorkStateIdle {
				continue
			}
			switch event.Work.StopState {
			case apitypes.ParticipantWorkStopStateStopped, "":
				return true
			default:
				return false
			}
		}
	}
}

func (h *Handler) writeParticipantQueueError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, channel.ErrQueueItemActive):
		http.Error(w, "queue_item_active", http.StatusConflict)
	case errors.Is(err, channel.ErrQueueItemHeld):
		http.Error(w, "queue_item_held", http.StatusConflict)
	case errors.Is(err, channel.ErrQueueItemPromoting):
		http.Error(w, "queue_item_promoting", http.StatusConflict)
	case errors.Is(err, channel.ErrQueueItemStale):
		http.Error(w, "queue_item_stale", http.StatusConflict)
	case errors.Is(err, channel.ErrQueueItemNotFound):
		http.Error(w, "queue_item_not_found", http.StatusNotFound)
	case errors.Is(err, channel.ErrQueueFull):
		http.Error(w, "queue_full", http.StatusConflict)
	case errors.Is(err, channel.ErrQueueUnavailable):
		http.Error(w, "queue_unavailable", http.StatusServiceUnavailable)
	case errors.Is(err, im.ErrMessageNotSender):
		http.Error(w, "message_not_sender", http.StatusForbidden)
	case errors.Is(err, im.ErrMessageNotPending):
		http.Error(w, "message_not_pending", http.StatusConflict)
	case errors.Is(err, im.ErrMessageHasThreadReplies):
		http.Error(w, "message_has_thread_replies", http.StatusConflict)
	case errors.Is(err, im.ErrMessageNotFound):
		http.Error(w, "message_not_found", http.StatusNotFound)
	case errors.Is(err, worklease.ErrConflict):
		http.Error(w, "work_conflict", http.StatusConflict)
	case errors.Is(err, worklease.ErrTurnControlTimedOut), errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "turn_stop_timed_out", http.StatusGatewayTimeout)
	default:
		http.Error(w, "participant queue failed", http.StatusInternalServerError)
	}
}
