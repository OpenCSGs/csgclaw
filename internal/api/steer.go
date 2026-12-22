package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/ingress"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
)

type steerMessageRequest struct {
	RoomID        string `json:"room_id"`
	ParticipantID string `json:"participant_id"`
	Content       string `json:"content"`
	ThreadRootID  string `json:"thread_root_id,omitempty"`
	// LeaseID is the work lease the caller saw on screen. It names the exact
	// turn the guidance belongs to; without it a request that arrives after the
	// turn ended would be steered into whichever turn started next.
	LeaseID string `json:"lease_id"`
}

type steerMessageResponse struct {
	RoomID        string `json:"room_id"`
	ParticipantID string `json:"participant_id"`
	ThreadRootID  string `json:"thread_root_id,omitempty"`
}

const steerReceiptTimeout = 6 * time.Second

// handleSteerMessage injects guidance into the turn that is already running.
// It never creates a chat message and never opens a new turn: when the agent is
// idle the caller must fall back to the normal queued send path.
func (h *Handler) handleSteerMessage(w http.ResponseWriter, r *http.Request) {
	var req steerMessageRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_steer_request", "steer request must be a JSON object with room_id, participant_id and content")
		return
	}
	req.RoomID = strings.TrimSpace(req.RoomID)
	req.ParticipantID = strings.TrimSpace(req.ParticipantID)
	req.Content = strings.TrimSpace(req.Content)
	req.ThreadRootID = strings.TrimSpace(req.ThreadRootID)
	req.LeaseID = strings.TrimSpace(req.LeaseID)
	if req.RoomID == "" || req.ParticipantID == "" || req.Content == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_steer_request", "room_id, participant_id and content are required")
		return
	}
	if req.LeaseID == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "invalid_steer_request", "lease_id is required: guidance must name the turn it answers")
		return
	}
	if h.channelSteers == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "steer_unavailable", "mid-turn guidance is not available in this deployment")
		return
	}
	if h.im == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "steer_unavailable", "room state is not available")
		return
	}
	room, found := h.im.Room(req.RoomID)
	if !found {
		writeCodedAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}
	if room.CloudAgent != nil {
		writeCodedAPIError(w, http.StatusConflict, "no_active_turn", "cloud tasks do not accept mid-turn guidance")
		return
	}
	if h.participant == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "steer_unavailable", "participant state is not available")
		return
	}
	target, ok := h.participant.Get(participant.ChannelCSGClaw, req.ParticipantID)
	if !ok || target.Type != participant.TypeAgent {
		writeCodedAPIError(w, http.StatusNotFound, "participant_not_found", "agent participant not found")
		return
	}
	targetBridge := h.participantBridgeTargetForRoomMember(req.ParticipantID)
	if !targetMatchesRoomMember(h.im, targetBridge, room.Members) {
		writeCodedAPIError(w, http.StatusNotFound, "participant_not_found", "agent participant is not a member of this room")
		return
	}
	if req.ThreadRootID != "" {
		if _, err := h.im.GetThread(room.ID, req.ThreadRootID); err != nil {
			writeCodedAPIError(w, http.StatusNotFound, "thread_not_found", "thread root not found in this room")
			return
		}
	}
	// Without a work registry this deployment never publishes the lease the
	// caller replies to, which is a deployment gap rather than a stale turn.
	reader, ok := h.participantWork.(participantWorkReader)
	if !ok || reader == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "steer_unavailable", "this deployment does not publish work leases, so guidance cannot be bound to a turn")
		return
	}
	work, ok := steerTargetWork(reader, req.ParticipantID, room.ID, req.ThreadRootID, req.LeaseID)
	if !ok {
		writeCodedAPIError(w, http.StatusConflict, "steer_stale_turn", "the turn you replied to has already ended; send the message normally so it can be queued")
		return
	}
	// A lease without the steer capability belongs to a runtime that never
	// reads guidance from its turn; enqueuing would only end in a timeout.
	if !slices.Contains(work.Capabilities, apitypes.ParticipantWorkCapabilitySteerV1) {
		writeCodedAPIError(w, http.StatusConflict, "steer_unsupported", "this runtime cannot accept mid-turn guidance; send the message normally so it can be queued")
		return
	}
	event := channel.Event{
		RoomID:        room.ID,
		ParticipantID: req.ParticipantID,
		Text:          req.Content,
		ThreadRootID:  req.ThreadRootID,
		// Naming the turn's source message lets the worker refuse guidance for a
		// turn it no longer owns instead of injecting it into the next one.
		MessageID: strings.TrimSpace(work.RequestID),
		// A task turn is registered under a conversation key that includes its
		// task. The lease is the only place that scope is published, so it has to
		// travel with the event; without it the worker looks in the room scope
		// and calls a live task turn stale.
		TaskID:      strings.TrimSpace(work.TaskID),
		RoomManager: room.IsOnDemand() && targetMatchesRoomMember(h.im, targetBridge, []string{room.ManagerID}),
	}
	receipt, err := h.channelSteers.SteerParticipant(req.ParticipantID, event)
	if err != nil {
		if errors.Is(err, ingress.ErrStaleTurn) {
			writeCodedAPIError(w, http.StatusConflict, "steer_stale_turn", "the turn you replied to has already ended; send the message normally so it can be queued")
			return
		}
		if errors.Is(err, ingress.ErrNoActiveTurn) {
			writeCodedAPIError(w, http.StatusConflict, "no_active_turn", "the agent is not running a turn; send the message normally so it can be queued")
			return
		}
		if errors.Is(err, ingress.ErrTurnNotSteerable) {
			writeCodedAPIError(w, http.StatusConflict, "turn_not_steerable", "the running turn cannot accept guidance; send the message normally so it can be queued")
			return
		}
		if errors.Is(err, ingress.ErrSteerUnsupported) {
			writeCodedAPIError(w, http.StatusConflict, "steer_unsupported", "this runtime cannot accept mid-turn guidance; send the message normally so it can be queued")
			return
		}
		if errors.Is(err, ingress.ErrSteerUncertain) {
			writeCodedAPIError(w, http.StatusGatewayTimeout, "steer_timeout", "the runtime did not confirm whether the guidance was accepted; check the turn before retrying")
			return
		}
		slog.Warn("steer participant failed before the turn accepted guidance",
			"participant_id", req.ParticipantID, "room_id", req.RoomID, "error", err)
		writeCodedAPIError(w, http.StatusBadGateway, "steer_rejected", "the runtime rejected the guidance; send the message normally so it can be queued")
		return
	}
	if receipt == nil {
		writeCodedAPIError(w, http.StatusBadGateway, "steer_rejected", "the runtime did not acknowledge mid-turn guidance")
		return
	}
	timer := time.NewTimer(steerReceiptTimeout)
	defer timer.Stop()
	select {
	case err := <-receipt:
		if err == nil {
			writeJSON(w, http.StatusAccepted, steerMessageResponse{
				RoomID:        req.RoomID,
				ParticipantID: req.ParticipantID,
				ThreadRootID:  req.ThreadRootID,
			})
			return
		}
		if errors.Is(err, ingress.ErrNoActiveTurn) {
			writeCodedAPIError(w, http.StatusConflict, "no_active_turn", "the turn ended before the guidance reached it")
			return
		}
		if errors.Is(err, ingress.ErrTurnNotSteerable) {
			writeCodedAPIError(w, http.StatusConflict, "turn_not_steerable", "the running turn cannot accept guidance; send the message normally so it can be queued")
			return
		}
		if errors.Is(err, ingress.ErrSteerUnsupported) {
			writeCodedAPIError(w, http.StatusConflict, "steer_unsupported", "this runtime cannot accept mid-turn guidance; send the message normally so it can be queued")
			return
		}
		if errors.Is(err, ingress.ErrSteerUncertain) {
			writeCodedAPIError(w, http.StatusGatewayTimeout, "steer_timeout", "the runtime did not confirm whether the guidance was accepted; check the turn before retrying")
			return
		}
		slog.Warn("steer participant received an unrecognized runtime rejection",
			"participant_id", req.ParticipantID, "room_id", req.RoomID, "error", err)
		writeCodedAPIError(w, http.StatusBadGateway, "steer_rejected", "the runtime rejected the guidance; send the message normally so it can be queued")
	case <-r.Context().Done():
		writeCodedAPIError(w, http.StatusRequestTimeout, "steer_cancelled", "the request was cancelled before the runtime acknowledged it")
	case <-timer.C:
		writeCodedAPIError(w, http.StatusGatewayTimeout, "steer_timeout", "the runtime did not acknowledge mid-turn guidance in time")
	}
}

// steerTargetWork resolves the lease the caller observed to the work row that
// still owns that turn. The lease is the only handle the UI has: request and room
// ids alone cannot tell two consecutive turns apart.
func steerTargetWork(reader participantWorkReader, participantID, roomID, threadRootID, leaseID string) (apitypes.ParticipantWorkUpdate, bool) {
	for _, work := range reader.ActiveWorkForParticipant(participantID) {
		if strings.TrimSpace(work.RoomID) != roomID ||
			strings.TrimSpace(work.ThreadRootID) != threadRootID ||
			strings.TrimSpace(work.LeaseID) != leaseID ||
			strings.TrimSpace(work.RequestID) == "" {
			continue
		}
		return work, true
	}
	return apitypes.ParticipantWorkUpdate{}, false
}

// targetMatchesRoomMember checks every identity alias a participant may appear
// under in the room roster (participant id, channel user, agent id).
func targetMatchesRoomMember(rooms *im.Service, target participantBridgeTarget, members []string) bool {
	for _, alias := range target.aliases {
		if roomHasMemberAlias(rooms, members, alias) {
			return true
		}
	}
	return false
}
