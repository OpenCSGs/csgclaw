package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel/csgclaw/ingress"
	"csgclaw/internal/im"
	"csgclaw/internal/worklease"
)

// ParticipantQueueService is the read/act surface of the built-in IM ingress
// queue. Delete removes a message that has not started yet; a turn that already
// started is stopped through the work controls instead.
type ParticipantQueueService interface {
	ParticipantQueue(participantID string) (apitypes.ParticipantQueueSnapshot, bool)
	DeleteParticipantMessage(participantID, messageID string) (im.Message, error)
	PromoteParticipantMessage(participantID, messageID string) error
}

// SetParticipantQueue wires the ingress queue that backs the pending panel.
func (h *Handler) SetParticipantQueue(service ParticipantQueueService) {
	if h == nil {
		return
	}
	h.participantQueue = service
}

func (h *Handler) participantQueueTarget(w http.ResponseWriter, r *http.Request) (string, bool) {	if strings.TrimSpace(pathValue(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return "", false
	}
	participantID := h.resolveParticipantChannelUserID("csgclaw", pathValue(r, "id"))
	if strings.TrimSpace(participantID) == "" {
		http.NotFound(w, r)
		return "", false
	}
	return h.requireParticipantBridgeID(w, r, participantID)
}

// listParticipantQueue reports what a participant is running and what is still
// waiting behind it. No live worker reads as an empty queue: nothing can be
// waiting for a participant that is not running.
func (h *Handler) listParticipantQueue(w http.ResponseWriter, r *http.Request) {
	participantID, ok := h.participantQueueTarget(w, r)
	if !ok {
		return
	}
	if h.participantQueue == nil {
		writeJSON(w, http.StatusOK, apitypes.ParticipantQueueSnapshot{
			ParticipantID: participantID,
			Running:       []apitypes.ParticipantQueueItem{},
			Items:         []apitypes.ParticipantQueueItem{},
		})
		return
	}
	snapshot, _ := h.participantQueue.ParticipantQueue(participantID)
	if snapshot.Running == nil {
		snapshot.Running = []apitypes.ParticipantQueueItem{}
	}
	if snapshot.Items == nil {
		snapshot.Items = []apitypes.ParticipantQueueItem{}
	}
	writeJSON(w, http.StatusOK, snapshot)
}

// deleteParticipantQueueMessage removes a waiting message. Withdrawing it to the
// composer and deleting it outright are the same server-side act: the message
// leaves the queue and the transcript. Only the client decides whether the text
// goes back into the input box, so the response carries the text it removed.
func (h *Handler) deleteParticipantQueueMessage(w http.ResponseWriter, r *http.Request) {
	participantID, ok := h.participantQueueTarget(w, r)
	if !ok {
		return
	}
	messageID := strings.TrimSpace(pathValue(r, "message_id"))
	if messageID == "" {
		http.Error(w, "invalid message id", http.StatusBadRequest)
		return
	}
	if h.participantQueue == nil {
		writeAgentSessionError(w, http.StatusNotFound, "message_not_queued",
			"no participant queue is running for this server", nil)
		return
	}
	message, err := h.participantQueue.DeleteParticipantMessage(participantID, messageID)
	if err != nil {
		writeParticipantQueueDeleteError(w, err)
		return
	}
	result := participantQueueDeleteResult{
		MessageID:   messageID,
		State:       "deleted",
		Text:        message.Content,
		Attachments: message.Attachments,
	}
	if result.Attachments == nil {
		result.Attachments = []im.MessageAttachment{}
	}
	writeJSON(w, http.StatusOK, result)
}

// participantQueueDeleteResult is what the client needs to undo its own view:
// the text that left the queue, and the attachments it cannot put back.
type participantQueueDeleteResult struct {
	MessageID   string                 `json:"message_id"`
	State       string                 `json:"state"`
	Text        string                 `json:"text"`
	Attachments []im.MessageAttachment `json:"attachments"`
}

func writeParticipantQueueDeleteError(w http.ResponseWriter, err error) {
	var referenced *im.MessageReferencedError
	if errors.As(err, &referenced) {
		writeAgentSessionError(w, http.StatusBadRequest, "message_referenced", referenced.Reason, nil)
		return
	}
	writeParticipantQueueError(w, err)
}

func (h *Handler) dispatchParticipantQueueMessage(w http.ResponseWriter, r *http.Request) {
	participantID, ok := h.participantQueueTarget(w, r)
	if !ok {
		return
	}
	messageID := strings.TrimSpace(pathValue(r, "message_id"))
	if messageID == "" {
		http.Error(w, "invalid message id", http.StatusBadRequest)
		return
	}
	if h.participantQueue == nil {
		writeAgentSessionError(w, http.StatusNotFound, "message_not_queued",
			"no participant queue is running for this server", nil)
		return
	}
	snapshot, _ := h.participantQueue.ParticipantQueue(participantID)
	result := participantQueueDispatchResult{MessageID: messageID}
	for _, item := range snapshot.Items {
		if item.MessageID == messageID {
			result.RoomID = item.RoomID
			break
		}
	}
	if result.RoomID == "" {
		writeAgentSessionError(w, http.StatusNotFound, "message_not_queued",
			"only a message that is still waiting can be sent immediately", nil)
		return
	}

	// Stop first, then promote. The queue only hands off its head after the
	// running turn reaches a terminal state, so interrupting is what makes
	// "now" now. A stop that cannot be delivered is reported, not assumed.
	result.StopRequested, result.StopConfirmed, result.StopError, result.LeaseID = h.stopParticipantTurn(r, participantID, result.RoomID)
	if err := h.participantQueue.PromoteParticipantMessage(participantID, messageID); err != nil {
		writeParticipantQueueError(w, err)
		return
	}
	result.Promoted = true
	writeJSON(w, http.StatusAccepted, result)
}

// participantQueueDispatchResult keeps the two facts separate: the message is
// now first in line, and the turn that was running did or did not stop.
type participantQueueDispatchResult struct {
	MessageID     string `json:"message_id"`
	RoomID        string `json:"room_id"`
	Promoted      bool   `json:"promoted"`
	StopRequested bool   `json:"stop_requested"`
	StopConfirmed bool   `json:"stop_confirmed"`
	StopError     string `json:"stop_error,omitempty"`
	LeaseID       string `json:"lease_id,omitempty"`
}

// participantWorkLister is the read side of the work registry this handler
// needs to find the turn that is currently holding a room.
type participantWorkLister interface {
	ActiveWorkForParticipant(participantID string) []apitypes.ParticipantWorkUpdate
}

// stopParticipantTurn asks the runtime that owns the room to stop. It reports
// requested and confirmed separately, because a stop that was queued is not a
// stop that the runtime acknowledged.
func (h *Handler) stopParticipantTurn(r *http.Request, participantID, roomID string) (requested, confirmed bool, detail, leaseID string) {
	if h.participantWork == nil {
		return false, false, "", ""
	}
	lister, ok := h.participantWork.(participantWorkLister)
	if !ok {
		return false, false, "", ""
	}
	controller, ok := h.participantWork.(worklease.ParticipantWorkController)
	if !ok {
		return false, false, "participant work controls are not configured", ""
	}
	for _, work := range lister.ActiveWorkForParticipant(participantID) {
		if work.RoomID != roomID || work.State != apitypes.ParticipantWorkStateWorking {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), participantTurnStopTimeout)
		_, err := controller.RequestStop(ctx, participantID, apitypes.ParticipantWorkStopRequest{
			RoomID:    work.RoomID,
			LeaseID:   work.LeaseID,
			RequestID: work.RequestID,
		})
		cancel()
		if err != nil {
			return true, false, err.Error(), work.LeaseID
		}
		return true, true, "", work.LeaseID
	}
	return false, false, "", ""
}

func writeParticipantQueueError(w http.ResponseWriter, err error) {	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]string{"state": apitypes.ParticipantQueueStateDrained})
	case errors.Is(err, ingress.ErrAlreadyDispatched):
		writeAgentSessionError(w, http.StatusConflict, "message_already_dispatched",
			"the turn already started, so the message is part of the model context", nil)
	case errors.Is(err, ingress.ErrNotQueued):
		writeAgentSessionError(w, http.StatusNotFound, "message_not_queued",
			"the message is not waiting in this participant's queue", nil)
	case errors.Is(err, im.ErrMessageNotFound):
		writeAgentSessionError(w, http.StatusNotFound, "message_not_found",
			"the message is no longer in the room transcript", nil)
	default:
		writeAgentSessionError(w, http.StatusInternalServerError, "participant_queue_failed", err.Error(), nil)
	}
}
