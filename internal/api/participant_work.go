package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/worklease"
)

const (
	participantWorkStatusBodyLimit = 32 * 1024
	participantTurnStopTimeout     = 10 * time.Second
)

type autonomousStopRoomState struct {
	exists   bool
	hasState bool
	paused   bool
	sourceID string
}

func autonomousRoomStopState(room im.Room, ok bool) autonomousStopRoomState {
	if !ok {
		return autonomousStopRoomState{}
	}
	state := autonomousStopRoomState{exists: true}
	if room.AutonomousState != nil {
		state.hasState = true
		state.paused = room.AutonomousState.Paused
		state.sourceID = room.AutonomousState.SourceID
	}
	return state
}

type pendingAutonomousStop struct {
	count       int
	pauseFailed bool
	roomState   autonomousStopRoomState
	done        chan struct{}
}

func (h *Handler) beginAutonomousStop(roomID string) func() {
	h.autonomousStopsMu.Lock()
	if h.autonomousStops == nil {
		h.autonomousStops = make(map[string]*pendingAutonomousStop)
	}
	stop := h.autonomousStops[roomID]
	if stop == nil {
		stop = &pendingAutonomousStop{done: make(chan struct{})}
		h.autonomousStops[roomID] = stop
	}
	stop.count++
	h.autonomousStopsMu.Unlock()
	released := false
	return func() {
		h.autonomousStopsMu.Lock()
		defer h.autonomousStopsMu.Unlock()
		if released {
			return
		}
		released = true
		stop.count--
		if stop.count == 0 && !stop.pauseFailed {
			delete(h.autonomousStops, roomID)
			close(stop.done)
		}
	}
}

// retainAutonomousStop keeps the pending stop visible after an accepted stop
// whose room pause could not be persisted. New autonomous feedback stays
// blocked while the room remains in the state observed after that failure.
// If a later stop persists the pause, the room is deleted, or admission
// resumes the room from a newer human source, the stale guard is cleared.
func (h *Handler) retainAutonomousStop(roomID string) {
	room, ok := h.im.RoomHeader(roomID)
	h.autonomousStopsMu.Lock()
	defer h.autonomousStopsMu.Unlock()
	if stop := h.autonomousStops[roomID]; stop != nil {
		stop.pauseFailed = true
		stop.roomState = autonomousRoomStopState(room, ok)
	}
}

// clearStickyAutonomousStopLocked removes a failed-pause guard with no active
// stop. The caller holds autonomousStopsMu.
func (h *Handler) clearStickyAutonomousStopLocked(roomID string, stop *pendingAutonomousStop) bool {
	if stop == nil || h.autonomousStops[roomID] != stop || stop.count != 0 || !stop.pauseFailed {
		return false
	}
	delete(h.autonomousStops, roomID)
	close(stop.done)
	return true
}

// clearStickyAutonomousStopForRoom drops a retained failed-pause guard once
// the room has been deleted. An in-flight stop keeps its entry until release.
func (h *Handler) clearStickyAutonomousStopForRoom(roomID string) {
	h.autonomousStopsMu.Lock()
	defer h.autonomousStopsMu.Unlock()
	h.clearStickyAutonomousStopLocked(roomID, h.autonomousStops[roomID])
}

func (h *Handler) clearAutonomousStopPauseFailure(roomID string) {
	h.autonomousStopsMu.Lock()
	defer h.autonomousStopsMu.Unlock()
	stop := h.autonomousStops[roomID]
	if stop == nil {
		return
	}
	stop.pauseFailed = false
	if stop.count == 0 {
		delete(h.autonomousStops, roomID)
		close(stop.done)
	}
}

func (h *Handler) putParticipantWorkLease(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(chi.URLParam(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return
	}
	if !h.validateServerAccessToken(r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	leaseID := strings.TrimSpace(chi.URLParam(r, "lease_id"))
	if participantID == "" || !worklease.ValidID(leaseID) {
		http.Error(w, "invalid participant or lease id", http.StatusBadRequest)
		return
	}

	var request apitypes.ParticipantWorkLeaseRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	request.RoomID = strings.TrimSpace(request.RoomID)
	request.ThreadRootID = strings.TrimSpace(request.ThreadRootID)
	request.RequestID = strings.TrimSpace(request.RequestID)
	request.TaskID = strings.TrimSpace(request.TaskID)
	request.Kind = strings.TrimSpace(request.Kind)
	if request.RoomID == "" || request.RequestID == "" || request.TaskAttempt < 0 || (request.TaskID == "" && request.TaskAttempt != 0) || request.Kind != apitypes.ParticipantWorkKindAgentTurn {
		http.Error(w, "room_id and request_id are required and kind must be agent_turn", http.StatusBadRequest)
		return
	}
	if h.participantWork == nil {
		http.Error(w, "participant work leases are not configured", http.StatusServiceUnavailable)
		return
	}

	ttl := 0
	ttlExplicit := request.TTLSeconds != nil
	if ttlExplicit {
		ttl = *request.TTLSeconds
	}
	lease := worklease.ParticipantWorkLease{
		ParticipantID: participantID,
		LeaseID:       leaseID,
		RoomID:        request.RoomID,
		ThreadRootID:  request.ThreadRootID,
		RequestID:     request.RequestID,
		TaskID:        request.TaskID,
		TaskAttempt:   request.TaskAttempt,
		Kind:          request.Kind,
		Capabilities:  append([]string(nil), request.Capabilities...),
		TTLSeconds:    ttl,
		TTLExplicit:   ttlExplicit,
	}
	var update apitypes.ParticipantWorkUpdate
	var err error
	legacyRenewal := false
	switch {
	case request.Renew != nil && *request.Renew:
		update, err = worklease.RenewLease(r.Context(), h.participantWork, lease)
	case request.Renew != nil && !*request.Renew:
		update, err = h.participantWork.StartOrRenew(r.Context(), lease)
	default:
		// Legacy PUT omitted the renew field for both initial creation and
		// renewal. Keep that creation contract for fresh IDs, while the
		// registry's closed/retired/forgotten records still reject late calls
		// on an old lease ID instead of resurrecting it at revision 1.
		legacyRenewal = true
		update, err = h.participantWork.StartOrRenew(r.Context(), lease)
	}
	if err != nil {
		if legacyRenewal && (errors.Is(err, worklease.ErrLeaseNotFound) || errors.Is(err, worklease.ErrClosed) || errors.Is(err, worklease.ErrLeaseForgotten)) {
			writeParticipantWorkLegacyError(w, err)
			return
		}
		h.writeParticipantWorkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, update)
}

const (
	participantWorkLegacyClosedCode        = "work_lease_closed"
	participantWorkLegacyForgottenCode     = "work_lease_forgotten"
	participantWorkLegacyRenewRequiredCode = "work_lease_renew_required"
)

// writeParticipantWorkLegacyError keeps the legacy omitted-renew PUT contract
// explicit: a remembered closed/retired ID and a compacted forgotten ID are
// different states and neither asks the caller to "upgrade the client".
func writeParticipantWorkLegacyError(w http.ResponseWriter, err error) {
	code := participantWorkLegacyRenewRequiredCode
	message := "work lease renewal required; start a new turn with a new lease_id"
	switch {
	case errors.Is(err, worklease.ErrLeaseForgotten):
		code = participantWorkLegacyForgottenCode
		message = "work lease was previously closed and forgotten; start a new turn with a new lease_id"
	case errors.Is(err, worklease.ErrClosed):
		code = participantWorkLegacyClosedCode
		message = "work lease is closed; start a new turn with a new lease_id"
	}
	writeJSON(w, http.StatusNotFound, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func (h *Handler) patchParticipantWorkLease(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(chi.URLParam(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return
	}
	if !h.validateServerAccessToken(r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	leaseID := strings.TrimSpace(chi.URLParam(r, "lease_id"))
	if participantID == "" || !worklease.ValidID(leaseID) {
		http.Error(w, "invalid participant or lease id", http.StatusBadRequest)
		return
	}
	controller, ok := h.participantWork.(worklease.ParticipantWorkController)
	if !ok {
		http.Error(w, "participant work leases are not configured", http.StatusServiceUnavailable)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, participantWorkStatusBodyLimit)
	var request apitypes.ParticipantWorkStatusPatchRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	update, accepted, err := controller.UpdateStatus(r.Context(), participantID, leaseID, request)
	if err != nil {
		h.writeParticipantWorkError(w, err)
		return
	}
	if !accepted {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, update)
}

func (h *Handler) stopParticipantWork(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(chi.URLParam(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	if participantID == "" {
		http.Error(w, "invalid participant id", http.StatusBadRequest)
		return
	}
	controller, ok := h.participantWork.(worklease.ParticipantWorkController)
	if !ok {
		http.Error(w, "participant work controls are not configured", http.StatusServiceUnavailable)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, participantWorkStatusBodyLimit)
	var request apitypes.ParticipantWorkStopRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	request.RoomID = strings.TrimSpace(request.RoomID)
	request.LeaseID = strings.TrimSpace(request.LeaseID)
	request.RequestID = strings.TrimSpace(request.RequestID)
	if request.RoomID == "" || request.RequestID == "" || !worklease.ValidID(request.LeaseID) {
		http.Error(w, "room_id, request_id, and a valid lease_id are required", http.StatusBadRequest)
		return
	}
	h.stopParticipantWorkLease(w, r, controller, participantID, request, r.URL.Query().Get("stop_all") == "true")
}

// stopParticipantWorkByRequest stops the room turn a message started when the
// browser no longer holds that turn's lease (reconnect, tab switch, a snapshot
// it never received). It never guesses: exactly one live lease in the room must
// match the request id and thread root.
func (h *Handler) stopParticipantWorkByRequest(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(chi.URLParam(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return
	}
	controller, ok := h.participantWork.(worklease.ParticipantWorkController)
	if !ok {
		http.Error(w, "participant work controls are not configured", http.StatusServiceUnavailable)
		return
	}
	reader, ok := h.participantWork.(roomWorkReader)
	if !ok {
		http.Error(w, "participant work controls are not configured", http.StatusServiceUnavailable)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, participantWorkStatusBodyLimit)
	var request participantWorkStopByRequestBody
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	request.RoomID = strings.TrimSpace(request.RoomID)
	request.RequestID = strings.TrimSpace(request.RequestID)
	request.ThreadRootID = strings.TrimSpace(request.ThreadRootID)
	request.SenderID = strings.TrimSpace(request.SenderID)
	if request.RoomID == "" || request.RequestID == "" {
		http.Error(w, "room_id and request_id are required", http.StatusBadRequest)
		return
	}
	if h.im != nil {
		if _, ok := h.im.Room(request.RoomID); !ok {
			http.Error(w, "room not found", http.StatusNotFound)
			return
		}
	}
	resolvedSender := ""
	if request.SenderID != "" && h.im != nil {
		resolvedSender = h.im.ResolveUserID(request.SenderID)
	}
	var matched *apitypes.ParticipantWorkUpdate
	for _, work := range reader.ActiveWork(request.RoomID) {
		if work.RoomID != request.RoomID || work.RequestID != request.RequestID {
			continue
		}
		if request.SenderID != "" && !h.workMatchesSenderIDs(work, request.SenderID, resolvedSender) {
			continue
		}
		if !h.workMatchesRequestThread(work, request.RoomID, request.RequestID, request.ThreadRootID) {
			continue
		}
		if matched != nil {
			http.Error(w, worklease.ErrConflict.Error(), http.StatusConflict)
			return
		}
		candidate := work
		matched = &candidate
	}
	if matched == nil {
		h.stopRequestTurnWithoutLease(w, r, controller, request, resolvedSender)
		return
	}
	response, finish, err := h.beginParticipantStop(r, controller, matched.ParticipantID, apitypes.ParticipantWorkStopRequest{
		LeaseID:   matched.LeaseID,
		RequestID: matched.RequestID,
		RoomID:    matched.RoomID,
	}, false)
	if err == nil {
		if finishErr := finish(); finishErr != nil {
			slog.Error("autonomous room pause failed after accepted lease stop",
				"room_id", request.RoomID, "request_id", request.RequestID, "participant_id", matched.ParticipantID, "error", finishErr)
		}
		writeJSON(w, http.StatusAccepted, response)
		return
	}
	var pauseErr participantStopPauseError
	if errors.As(err, &pauseErr) {
		roomTaskError(w, pauseErr.err)
		return
	}
	if !errors.Is(err, worklease.ErrLeaseNotFound) && !errors.Is(err, worklease.ErrClosed) && !errors.Is(err, worklease.ErrLeaseForgotten) {
		h.writeParticipantWorkError(w, err)
		return
	}
	// The matching lease was swept or closed between the active-work lookup
	// and RequestStop. Its stop intent was not recorded there, so continue with
	// the same request-level stop path instead of returning a stale 404/410.
	h.stopRequestTurnWithoutLease(w, r, controller, request, resolvedSender)
}

type participantWorkStopByRequestBody struct {
	RequestID    string `json:"request_id"`
	RoomID       string `json:"room_id"`
	SenderID     string `json:"sender_id,omitempty"`
	ThreadRootID string `json:"thread_root_id,omitempty"`
}

func (h *Handler) stopThreadRootForRequest(roomID, requestID, threadRootID string) string {
	threadRootID = strings.TrimSpace(threadRootID)
	if threadRootID == "" || h == nil || h.im == nil {
		return threadRootID
	}
	// Autonomous progress messages live under the deterministic Scion reply
	// topic while their work lease keeps the source event's empty thread root.
	// Normalize that alias before matching leases or runtime controllers.
	if topic := strings.TrimSpace(h.im.ScionReplyTopic(strings.TrimSpace(roomID), strings.TrimSpace(requestID))); topic != "" && threadRootID == topic {
		return ""
	}
	return threadRootID
}

func (h *Handler) hasLiveTurnTargetByRequest(
	controller worklease.ParticipantWorkController,
	request participantWorkStopByRequestBody,
	resolvedSender string,
) bool {
	checker, ok := controller.(interface {
		HasTurnTargetByRequest(participantID, roomID, requestID, threadRootID string) bool
	})
	if !ok {
		return false
	}
	threadRootID := h.stopThreadRootForRequest(request.RoomID, request.RequestID, request.ThreadRootID)
	participantIDs := h.participantIDsForTurnSender(request.SenderID, resolvedSender)
	if strings.TrimSpace(request.SenderID) == "" {
		return checker.HasTurnTargetByRequest("", request.RoomID, request.RequestID, threadRootID)
	}
	if len(participantIDs) == 0 {
		return false
	}
	for _, participantID := range participantIDs {
		if checker.HasTurnTargetByRequest(participantID, request.RoomID, request.RequestID, threadRootID) {
			return true
		}
	}
	return false
}

func (h *Handler) stopLiveTurnByRequest(
	ctx context.Context,
	controller worklease.ParticipantWorkController,
	request participantWorkStopByRequestBody,
	resolvedSender string,
) (bool, error) {
	stopper, ok := controller.(worklease.ParticipantWorkRequestStopper)
	if !ok {
		return false, nil
	}
	threadRootID := h.stopThreadRootForRequest(request.RoomID, request.RequestID, request.ThreadRootID)
	participantIDs := h.participantIDsForTurnSender(request.SenderID, resolvedSender)
	if strings.TrimSpace(request.SenderID) == "" {
		return stopper.StopTurnByRequest(ctx, "", request.RoomID, request.RequestID, threadRootID)
	}
	if len(participantIDs) == 0 {
		return false, nil
	}
	stopped := false
	for _, participantID := range participantIDs {
		accepted, err := stopper.StopTurnByRequest(ctx, participantID, request.RoomID, request.RequestID, threadRootID)
		if err != nil {
			return false, err
		}
		stopped = stopped || accepted
	}
	return stopped, nil
}

// stopRequestTurnWithoutLease handles a request-scoped stop when no active
// lease record matched (or it disappeared during RequestStop). Both entry
// points share this helper so they cannot drift in pause/reconcile behavior.
func (h *Handler) stopRequestTurnWithoutLease(
	w http.ResponseWriter,
	r *http.Request,
	controller worklease.ParticipantWorkController,
	request participantWorkStopByRequestBody,
	resolvedSender string,
) {
	if h.im == nil {
		http.Error(w, worklease.ErrLeaseNotFound.Error(), http.StatusNotFound)
		return
	}
	if request.SenderID != "" && len(h.participantIDsForTurnSender(request.SenderID, resolvedSender)) == 0 {
		// A sender-scoped stop must never widen to every participant when the
		// sender cannot be mapped; otherwise another agent on the same request
		// could be stopped or reconciled. Empty sender is the only wildcard.
		http.Error(w, worklease.ErrLeaseNotFound.Error(), http.StatusNotFound)
		return
	}
	if !h.im.HasTurnProgress(request.RoomID, request.RequestID, request.ThreadRootID, request.SenderID) {
		http.Error(w, worklease.ErrLeaseNotFound.Error(), http.StatusNotFound)
		return
	}
	// No live lease remains, but the runtime may still be executing the turn
	// (lease registration/registration renewal can fail without cancelling
	// it). Ask a registered runtime controller to stop first; a stale persisted
	// capability snapshot must not hide a live controller. Without a capability
	// bit, only an actual registered controller can bypass the gate; a legacy
	// ControlBus subscriber still needs the bit.
	stoppable := h.im.TurnProgressStoppable(request.RoomID, request.RequestID, request.ThreadRootID, request.SenderID)
	if !stoppable && !h.hasLiveTurnTargetByRequest(controller, request, resolvedSender) {
		http.Error(w, "turn does not advertise turn_stop_v1", http.StatusConflict)
		return
	}
	stopped, finish, stopErr := h.beginRequestParticipantStop(r, controller, request, resolvedSender)
	if stopErr != nil {
		var pauseErr participantStopPauseError
		if errors.As(stopErr, &pauseErr) {
			roomTaskError(w, pauseErr.err)
			return
		}
		h.writeParticipantWorkError(w, stopErr)
		return
	}
	if stopped {
		// A live runtime accepted the stop. Its normal completion path
		// publishes canceled/interrupted progress; claiming a terminal status
		// here would hide a still-running turn. If the autonomous room pause
		// fails, keep the pending-stop guard active and still return 202: the
		// turn stop already took effect, and a 500 would invite a retry whose
		// lease is gone while the guard blocks new autonomous dispatch.
		if err := finish(); err != nil {
			slog.Error("autonomous room pause failed after accepted request stop",
				"room_id", request.RoomID, "request_id", request.RequestID, "error", err)
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !stoppable {
		http.Error(w, "turn does not advertise turn_stop_v1", http.StatusConflict)
		return
	}
	// Verified no live runtime turn owns this request: the runtime may have
	// exited, been restarted, or failed before writing a terminal progress
	// update. Reconcile that persisted running turn instead of returning 404
	// and leaving every client rebuilding a stop button for an inactive turn.
	// Sender scoping keeps two agents answering the same source message
	// independent.
	reconciled, reconcileErr := h.im.InterruptTurnProgress(request.RoomID, request.RequestID, request.ThreadRootID, request.SenderID)
	if reconcileErr != nil {
		http.Error(w, fmt.Sprintf("reconcile turn progress: %v", reconcileErr), http.StatusInternalServerError)
		return
	}
	if !reconciled && !h.im.HasTurnProgress(request.RoomID, request.RequestID, request.ThreadRootID, request.SenderID) {
		http.Error(w, worklease.ErrLeaseNotFound.Error(), http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// beginRequestParticipantStop applies the same goal-pause and autonomous-stop
// guard semantics as beginParticipantStop before signaling a live controller
// by request, then returns the finalizer that commits an autonomous pause.
func (h *Handler) beginRequestParticipantStop(
	r *http.Request,
	controller worklease.ParticipantWorkController,
	request participantWorkStopByRequestBody,
	resolvedSender string,
) (bool, func() error, error) {
	var pauseSource string
	var autonomous bool
	if h.im != nil {
		pauseSource, autonomous = h.im.AutonomousPauseWatermark(request.RoomID)
	}
	finishAutonomous := func() {}
	if autonomous {
		finishAutonomous = h.beginAutonomousStop(request.RoomID)
	}
	if !autonomous {
		if h.roomTaskSvc == nil {
			slog.Debug("request-scoped stop has no room task service; skipping goal pause",
				"room_id", request.RoomID, "request_id", request.RequestID, "sender_id", request.SenderID)
		}
	}
	if !autonomous && h.roomTaskSvc != nil {
		// Pause goals before asking the runtime to stop so a worker cannot pick
		// up another goal in the cancel race. As with lease-scoped stops, a
		// failed stop keeps the goals paused on purpose; rolling back would
		// re-dispatch assigned children and race with concurrent workers.
		participants := h.stopParticipantsByRequest(controller, request, resolvedSender)
		if len(participants) == 0 {
			slog.Warn("request-scoped stop resolved no participant goals to pause",
				"room_id", request.RoomID, "request_id", request.RequestID, "sender_id", request.SenderID)
		}
		var pauseErrs []error
		matchedGoals := 0
		for _, participantID := range participants {
			matched, err := h.pauseLiveParticipantGoals(participantID, request.RoomID, request.RequestID)
			if matched {
				matchedGoals++
			}
			if err != nil {
				pauseErrs = append(pauseErrs, fmt.Errorf("pause participant %s: %w", participantID, err))
			}
		}
		if len(participants) > 0 && matchedGoals == 0 && len(pauseErrs) == 0 {
			slog.Warn("request-scoped stop resolved participants but paused no matching goal",
				"room_id", request.RoomID, "request_id", request.RequestID, "sender_id", request.SenderID,
				"participants", participants)
		}
		if len(pauseErrs) > 0 {
			finishAutonomous()
			return false, nil, participantStopPauseError{err: errors.Join(pauseErrs...)}
		}
	}
	stopCtx, cancel := context.WithTimeout(r.Context(), participantTurnStopTimeout)
	stopped, stopErr := h.stopLiveTurnByRequest(stopCtx, controller, request, resolvedSender)
	cancel()
	if stopErr != nil {
		finishAutonomous()
		return false, nil, stopErr
	}
	if !stopped {
		finishAutonomous()
		return false, nil, nil
	}
	finish := func() error {
		if !autonomous {
			return nil
		}
		return h.commitAutonomousStopPause(request.RoomID, pauseSource, finishAutonomous)
	}
	return true, finish, nil
}

// commitAutonomousStopPause releases this stop's pending guard only after the
// room pause is durable. A failed pause keeps a sticky guard (pauseFailed) so
// feedback cannot dispatch while the room is still unpaused; a later successful
// stop clears that guard.
func (h *Handler) commitAutonomousStopPause(roomID, pauseSource string, release func()) error {
	err := h.im.PauseAutonomousRoom(roomID, pauseSource)
	if err != nil {
		if errors.Is(err, im.ErrRoomNotFound) {
			// The room is gone, so there is nothing left to block; clear any
			// sticky failure from an earlier failed pause before releasing.
			h.clearAutonomousStopPauseFailure(roomID)
			release()
			return nil
		}
		h.retainAutonomousStop(roomID)
		release()
		return err
	}
	h.clearAutonomousStopPauseFailure(roomID)
	release()
	return nil
}

func (h *Handler) stopParticipantsByRequest(
	controller worklease.ParticipantWorkController,
	request participantWorkStopByRequestBody,
	resolvedSender string,
) []string {
	threadRootID := h.stopThreadRootForRequest(request.RoomID, request.RequestID, request.ThreadRootID)
	seen := make(map[string]struct{})
	var ids []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	senderIDs := h.participantIDsForTurnSender(request.SenderID, resolvedSender)
	for _, id := range senderIDs {
		add(id)
	}
	resolver, ok := controller.(worklease.ParticipantWorkRequestParticipants)
	if !ok {
		return ids
	}
	seeds := senderIDs
	if len(seeds) == 0 {
		if strings.TrimSpace(request.SenderID) != "" {
			return ids
		}
		seeds = []string{""}
	}
	for _, seed := range seeds {
		for _, id := range resolver.TurnParticipantsByRequest(seed, request.RoomID, request.RequestID, threadRootID) {
			add(id)
		}
	}
	return ids
}

func (h *Handler) participantIDsForTurnSender(senderID, resolved string) []string {
	if h == nil || h.participant == nil || strings.TrimSpace(senderID) == "" {
		return nil
	}
	senderID = strings.TrimSpace(senderID)
	if resolved == "" {
		resolved = senderID
		if h.im != nil {
			resolved = h.im.ResolveUserID(senderID)
		}
	}
	seen := make(map[string]struct{})
	var ids []string
	for _, item := range h.participant.List(participant.ListOptions{Channel: participant.ChannelCSGClaw}) {
		matched := false
		for _, candidate := range []string{item.ID, item.ChannelUserRef} {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			if candidate == senderID || candidate == resolved {
				matched = true
				break
			}
			if h.im != nil && h.im.ResolveUserID(candidate) == resolved {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func (h *Handler) workMatchesSenderIDs(work apitypes.ParticipantWorkUpdate, senderID, resolved string) bool {
	if h.workMatchesSender(work, strings.TrimSpace(senderID)) {
		return true
	}
	resolved = strings.TrimSpace(resolved)
	return resolved != "" && resolved != strings.TrimSpace(senderID) && h.workMatchesSender(work, resolved)
}

func (h *Handler) workMatchesSender(work apitypes.ParticipantWorkUpdate, senderID string) bool {
	if senderID == "" {
		return true
	}
	for _, candidate := range []string{work.UserID, work.ParticipantID} {
		if candidate == "" {
			continue
		}
		if candidate == senderID {
			return true
		}
		if h.im != nil && h.im.ResolveUserID(candidate) == senderID {
			return true
		}
	}
	return false
}

func (h *Handler) workMatchesRequestThread(work apitypes.ParticipantWorkUpdate, roomID, requestID, threadRootID string) bool {
	leaseThread := strings.TrimSpace(work.ThreadRootID)
	if leaseThread == threadRootID {
		return true
	}
	// Autonomous Scion progress is delivered under the source reply topic
	// while the lease keeps the source event's empty thread root. Match that
	// deterministic topic instead of treating the lease as unrelated.
	return leaseThread == "" && threadRootID != "" && h.im != nil &&
		threadRootID == strings.TrimSpace(h.im.ScionReplyTopic(roomID, requestID))
}

type participantStopPauseError struct {
	err error
}

func (e participantStopPauseError) Error() string { return e.err.Error() }
func (e participantStopPauseError) Unwrap() error { return e.err }

// beginParticipantStop pauses dependent work, asks the runtime to stop the
// turn, and returns the finalizer that commits an autonomous-room pause. A
// non-nil error means the runtime did not acknowledge the stop; callers must
// not publish a terminal status in that case.
func (h *Handler) beginParticipantStop(
	r *http.Request,
	controller worklease.ParticipantWorkController,
	participantID string,
	request apitypes.ParticipantWorkStopRequest,
	stopAll bool,
) (apitypes.ParticipantWorkStopResponse, func() error, error) {
	var pauseSource string
	var autonomous bool
	if h.im != nil {
		pauseSource, autonomous = h.im.AutonomousPauseWatermark(request.RoomID)
	}
	finishAutonomous := func() {}
	if autonomous {
		finishAutonomous = h.beginAutonomousStop(request.RoomID)
	}
	if !autonomous && h.roomTaskSvc != nil {
		// Pause goals before asking the runtime to stop so a worker cannot pick
		// up another goal in the cancel race. If RequestStop then fails we keep
		// the goals paused on purpose: rolling back would re-dispatch assigned
		// children and race with concurrent workers. The user-visible boundary
		// (targets paused while the turn may still be running) is documented in
		// docs/tech/agent-working-status/README.zh.md.
		if err := h.pauseParticipantGoals(participantID, request, stopAll); err != nil {
			finishAutonomous()
			return apitypes.ParticipantWorkStopResponse{}, nil, participantStopPauseError{err: err}
		}
	}
	stopCtx, cancel := context.WithTimeout(r.Context(), participantTurnStopTimeout)
	defer cancel()
	response, err := controller.RequestStop(stopCtx, participantID, request)
	if err != nil {
		finishAutonomous()
		return apitypes.ParticipantWorkStopResponse{}, nil, err
	}
	finish := func() error {
		if !autonomous {
			return nil
		}
		return h.commitAutonomousStopPause(request.RoomID, pauseSource, finishAutonomous)
	}
	return response, finish, nil
}

func (h *Handler) stopParticipantWorkLease(
	w http.ResponseWriter,
	r *http.Request,
	controller worklease.ParticipantWorkController,
	participantID string,
	request apitypes.ParticipantWorkStopRequest,
	stopAll bool,
) {
	response, finish, err := h.beginParticipantStop(r, controller, participantID, request, stopAll)
	if err != nil {
		var pauseErr participantStopPauseError
		if errors.As(err, &pauseErr) {
			roomTaskError(w, pauseErr.err)
			return
		}
		h.writeParticipantWorkError(w, err)
		return
	}
	if err := finish(); err != nil {
		slog.Error("autonomous room pause failed after accepted lease stop",
			"room_id", request.RoomID, "lease_id", request.LeaseID, "participant_id", participantID, "error", err)
	}
	writeJSON(w, http.StatusAccepted, response)
}

func (h *Handler) deleteParticipantWorkLease(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(chi.URLParam(r, "channel")) != "csgclaw" {
		http.NotFound(w, r)
		return
	}
	if !h.validateServerAccessToken(r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	participantID := strings.TrimSpace(chi.URLParam(r, "id"))
	leaseID := strings.TrimSpace(chi.URLParam(r, "lease_id"))
	if participantID == "" || !worklease.ValidID(leaseID) {
		http.Error(w, "invalid participant or lease id", http.StatusBadRequest)
		return
	}
	if h.participantWork == nil {
		http.Error(w, "participant work leases are not configured", http.StatusServiceUnavailable)
		return
	}
	outcome := apitypes.ParticipantWorkOutcomeReleased
	r.Body = http.MaxBytesReader(w, r.Body, participantWorkStatusBodyLimit)
	var request apitypes.ParticipantWorkReleaseRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	} else if err == nil {
		if err := ensureJSONEOF(decoder); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if value := strings.TrimSpace(request.Outcome); value != "" {
			outcome = value
		}
	}
	var err error
	if finisher, ok := h.participantWork.(worklease.ParticipantWorkFinisher); ok {
		err = finisher.Finish(r.Context(), participantID, leaseID, outcome)
	} else {
		err = h.participantWork.Stop(r.Context(), participantID, leaseID)
	}
	if err != nil {
		h.writeParticipantWorkError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) writeParticipantWorkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, worklease.ErrParticipantNotFound), errors.Is(err, worklease.ErrRoomNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, worklease.ErrLeaseNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, worklease.ErrNotRoomMember):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, worklease.ErrConflict), errors.Is(err, worklease.ErrTurnControlUnresolvable):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, worklease.ErrInvalidStatus):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, worklease.ErrRateLimited):
		w.Header().Set("Retry-After", "1")
		http.Error(w, err.Error(), http.StatusTooManyRequests)
	case errors.Is(err, worklease.ErrTurnControlTimedOut):
		http.Error(w, err.Error(), http.StatusGatewayTimeout)
	case errors.Is(err, worklease.ErrTurnControlFailed):
		http.Error(w, err.Error(), http.StatusBadGateway)
	case errors.Is(err, worklease.ErrClosed), errors.Is(err, worklease.ErrLeaseForgotten):
		epoch := ""
		if source, ok := h.participantWork.(interface{ Epoch() string }); ok {
			epoch = source.Epoch()
		}
		writeJSON(w, http.StatusGone, apitypes.ParticipantWorkClosedResponse{
			Error:         err.Error(),
			RegistryEpoch: epoch,
		})
	case errors.Is(err, worklease.ErrUnavailable):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return fmt.Errorf("decode request: %w", err)
	}
	return fmt.Errorf("decode request: multiple JSON values")
}
