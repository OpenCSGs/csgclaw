package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/relay"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/worklease"
)

type agentSessionRelayTurn struct {
	ScionWorkspace string `json:"scion_workspace,omitempty"`
	TranscriptID   string `json:"transcript_id,omitempty"`
	CallerName     string `json:"caller_name,omitempty"`
	CallerAccount  string `json:"caller_account,omitempty"`
	CallerDevice   string `json:"caller_device,omitempty"`
	ResponseID     string `json:"response_id"`
	ExecutionMode  string `json:"execution_mode"`
}

func (h *Handler) prepareRelaySession(r *http.Request, selected agentengine.Agent, sessionID string, input *agentSessionInput) error {
	if h.im == nil || !strings.HasPrefix(sessionID, "relay-") || !agentSessionIDPattern.MatchString(input.relayTurn.ResponseID) || input.userInput {
		return fmt.Errorf("invalid internal relay session")
	}
	mode := input.relayTurn.ExecutionMode
	if mode != relay.ExecutionStandard && (mode != relay.ExecutionReadOnly || selected.Spec.Runtime.Adapter != "codex") {
		return fmt.Errorf("unsupported relay execution mode")
	}
	if input.relayTurn.ScionWorkspace != "" && (mode != relay.ExecutionStandard || selected.Spec.Runtime.Adapter != "codex" || selected.Spec.Runtime.Sandboxed) {
		return fmt.Errorf("Scion tasks require a local Codex agent")
	}
	local := h.presentEngineAgentForRequest(r, selected)
	if local.UserID == "" {
		return fmt.Errorf("the local agent has no task participant")
	}
	var configuration *taskconfig.Config
	if mode == relay.ExecutionReadOnly {
		configuration = &taskconfig.Config{ExecutionMode: mode}
	}
	transcriptID := input.relayTurn.TranscriptID
	if transcriptID == "" {
		transcriptID = sessionID
	}
	if !strings.HasPrefix(transcriptID, "relay-") || !agentSessionIDPattern.MatchString(transcriptID) {
		return fmt.Errorf("invalid relay transcript ID")
	}
	identity := local.Name
	if account := relayIdentityLabel(input.relayTurn.CallerAccount); account != "" {
		identity = account
		if name := relayIdentityLabel(input.relayTurn.CallerName); name != "" {
			identity = name
		}
	} else if device := relayIdentityLabel(input.relayTurn.CallerDevice); device != "" {
		identity = device
	}
	origin := "AgenticHub"
	if input.relayTurn.ScionWorkspace != "" {
		origin = "CSGScion"
	}
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		ClientRequestID: transcriptID, CreatorID: im.AdminUserID, MemberIDs: []string{local.UserID},
		Title: origin + " · " + identity, Description: origin,
		IsDirect: true, TaskSession: true, Configuration: configuration,
	})
	if err != nil {
		return err
	}
	input.relayRoom, input.relayAgentUserID = &room, local.UserID
	input.relayParticipantIDs = local.ParticipantIDs
	return nil
}

func (input agentSessionInput) relayRoomConfiguration() *contract.RoomConfiguration {
	if input.relayRoom == nil {
		return nil
	}
	if workspace := input.relayTurn.ScionWorkspace; workspace != "" {
		return &contract.RoomConfiguration{RoomID: input.relayRoom.ID, ScionWorkspace: true, Configuration: taskconfig.Config{ExecutionMode: relay.ExecutionStandard, WorkspaceDir: workspace}}
	}
	if input.relayTurn.ExecutionMode != relay.ExecutionReadOnly {
		return nil
	}
	// Local edits to task settings cannot relax the remote execution policy.
	return &contract.RoomConfiguration{
		RoomID: input.relayRoom.ID, Configuration: taskconfig.Config{ExecutionMode: relay.ExecutionReadOnly},
	}
}

const relayTranscriptClientIDPrefix = "relay:"

var legacyRelayTranscriptRoomID = regexp.MustCompile(`^relay-[0-9a-f]{64}$`)

// Relay already executes these mirrored messages through the Session API.
// Older records used the client ID inside an AgenticHub transcript room.
func isRelaySessionTranscript(room im.Room, message im.Message) bool {
	if message.RelayTranscript != nil {
		return *message.RelayTranscript
	}
	if !room.TaskSession || !room.IsDirect || room.CloudAgent != nil || room.CreatedBy != im.AdminUserID ||
		room.Description != "AgenticHub" || !legacyRelayTranscriptRoomID.MatchString(room.ClientRequestID) {
		return false
	}
	id, ok := strings.CutPrefix(message.ClientMessageID, relayTranscriptClientIDPrefix)
	if !ok {
		return false
	}
	responseID, direction, ok := strings.Cut(id, ":")
	return ok && agentSessionIDPattern.MatchString(responseID) && (direction == "input" || direction == "output")
}

func (h *Handler) recordRelaySessionMessage(agentID, sessionID, roomID, senderID, requestID, content string, attachments []im.MessageAttachment, metadata map[string]any, selection *apitypes.ResourceSelection) (im.Message, error) {
	if strings.TrimSpace(content) == "" && len(attachments) == 0 && !selection.SingleSkill() {
		return im.Message{}, nil
	}
	uploads := make([]im.MessageAttachmentUpload, 0, len(attachments))
	for _, a := range attachments {
		file, err := h.im.SessionAttachmentFile(agentID, sessionID, a.ID)
		if err != nil {
			return im.Message{}, err
		}
		uploads = append(uploads, im.MessageAttachmentUpload{
			Name: a.Name, MediaType: a.MediaType, SizeBytes: a.SizeBytes,
			Open: func() (io.ReadCloser, error) { return file.Open() },
		})
	}
	message, created, err := h.im.CreateMessageOnce(im.CreateMessageRequest{
		RoomID: roomID, SenderID: senderID, ClientMessageID: relayTranscriptClientIDPrefix + requestID,
		Content: content, Attachments: uploads, Metadata: metadata, ResourceSelection: selection, RelayTranscript: true,
	})
	if err == nil && created {
		h.publishMessageCreated(roomID, message.SenderID, message)
	}
	return message, err
}

func (turn agentSessionRelayTurn) originMetadata(r *http.Request) map[string]any {
	metadata := map[string]any{"relay_origin": true}
	if account := relayIdentityLabel(turn.CallerAccount); account != "" {
		metadata["relay_account"] = account
		if name := relayIdentityLabel(turn.CallerName); name != "" {
			metadata["relay_account_name"] = name
		}
		// Device names are private across accounts. Never infer identity from a display name.
		if device := relayIdentityLabel(turn.CallerDevice); device != "" {
			status, err := appAuthStatus(r)
			if err == nil && status.Authenticated && status.UserUUID == account {
				metadata["relay_device"] = device
			}
		}
	} else if device := relayIdentityLabel(turn.CallerDevice); device != "" {
		metadata["relay_device"] = device
	}
	return metadata
}

func relayIdentityLabel(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 128 || !utf8.ValidString(value) ||
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) != -1 {
		return ""
	}
	return value
}

type relayTurnController struct {
	stop func(context.Context, agentruntime.TurnRef) error
	ref  func() (agentruntime.TurnRef, bool)
}

func (c *relayTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	if c == nil || c.stop == nil {
		return agentruntime.ErrTurnNotFound
	}
	return c.stop(ctx, ref)
}

func (c *relayTurnController) TurnRefForRequest(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
	if c == nil || c.ref == nil {
		return agentruntime.TurnRef{}, false
	}
	ref, ok := c.ref()
	if !ok || strings.TrimSpace(ref.RoomID) != strings.TrimSpace(roomID) ||
		strings.TrimSpace(ref.RequestID) != strings.TrimSpace(requestID) ||
		strings.TrimSpace(ref.ThreadRootID) != strings.TrimSpace(threadRootID) {
		return agentruntime.TurnRef{}, false
	}
	ref.ParticipantID = strings.TrimSpace(ref.ParticipantID)
	ref.LeaseID = strings.TrimSpace(ref.LeaseID)
	ref.RoomID = strings.TrimSpace(ref.RoomID)
	ref.ThreadRootID = strings.TrimSpace(ref.ThreadRootID)
	ref.RequestID = strings.TrimSpace(ref.RequestID)
	if ref.ParticipantID == "" || ref.LeaseID == "" {
		return agentruntime.TurnRef{}, false
	}
	return ref, true
}

var relayWorkRenewEvery = 5 * time.Second

func (h *Handler) reportRelayWork(ctx context.Context, turn agentSessionTurn, input agentSessionInput, requestID string) func(bool) {
	controller, ok := h.participantWork.(interface {
		worklease.ParticipantWorkController
		worklease.ParticipantWorkFinisher
		agentruntime.TurnControllerRegistrar
	})
	if !ok || input.relayRoom == nil || requestID == "" {
		return func(bool) {}
	}
	var localStop atomic.Bool
	capabilities := []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	type relayParticipant struct {
		participantID string
		current       func() worklease.ParticipantWorkLease
		stopPulse     func()
		done          chan struct{}
		unregister    func()
		finished      atomic.Bool
	}
	participants := make([]*relayParticipant, 0, len(input.relayParticipantIDs))
	for _, participantID := range input.relayParticipantIDs {
		lease := worklease.ParticipantWorkLease{
			ParticipantID: participantID,
			LeaseID:       worklease.NewID(),
			RoomID:        input.relayRoom.ID,
			RequestID:     requestID,
			Kind:          apitypes.ParticipantWorkKindAgentTurn,
			Capabilities:  append([]string(nil), capabilities...),
		}
		var leaseMu sync.Mutex
		currentLease := func() worklease.ParticipantWorkLease {
			leaseMu.Lock()
			defer leaseMu.Unlock()
			copy := lease
			copy.Capabilities = append([]string(nil), lease.Capabilities...)
			return copy
		}
		replaceLease := func(next worklease.ParticipantWorkLease) {
			leaseMu.Lock()
			lease = next
			leaseMu.Unlock()
		}
		participant := &relayParticipant{
			participantID: participantID,
			current:       currentLease,
		}
		turnControl := &relayTurnController{}
		turnControl.ref = func() (agentruntime.TurnRef, bool) {
			if participant.finished.Load() {
				return agentruntime.TurnRef{}, false
			}
			current := currentLease()
			return agentruntime.TurnRef{
				ParticipantID: current.ParticipantID,
				LeaseID:       current.LeaseID,
				RoomID:        current.RoomID,
				ThreadRootID:  current.ThreadRootID,
				RequestID:     current.RequestID,
			}, true
		}
		turnControl.stop = func(stopCtx context.Context, ref agentruntime.TurnRef) error {
			if participant.finished.Load() {
				return agentruntime.ErrTurnNotFound
			}
			current := currentLease()
			if ref.LeaseID != current.LeaseID || ref.RoomID != current.RoomID ||
				ref.ThreadRootID != current.ThreadRootID || ref.RequestID != current.RequestID {
				return agentruntime.ErrTurnNotFound
			}
			localStop.Store(true)
			turn.cancel()
			return h.agentEngine.Conversations(turn.agentID).Cancel(stopCtx, turn.conversationKey, turn.turnID)
		}
		unregister := controller.RegisterTurnController(participantID, turnControl)
		if _, err := controller.StartOrRenew(ctx, lease); err != nil {
			unregister()
			continue
		}
		_, _, err := controller.UpdateStatus(ctx, participantID, lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
			Sequence: 1, Phase: apitypes.ParticipantWorkPhaseWorking,
			Capabilities: append([]string(nil), capabilities...),
		})
		if err != nil {
			_ = controller.Stop(ctx, participantID, lease.LeaseID)
			unregister()
			// Keep already-started participants and their controllers alive;
			// one failed status report must not release leases/controllers for
			// other participants while the Relay turn is still running.
			continue
		}

		pulseCtx, stopPulse := context.WithCancel(ctx)
		done := make(chan struct{})
		participant.stopPulse = stopPulse
		participant.done = done
		participant.unregister = unregister
		participants = append(participants, participant)
		go func() {
			defer close(done)
			ticker := time.NewTicker(relayWorkRenewEvery)
			defer ticker.Stop()
			statusSequence := uint64(1)
			for {
				select {
				case <-pulseCtx.Done():
					return
				case <-ticker.C:
					current := currentLease()
					if _, err := worklease.RenewLease(pulseCtx, controller, current); err != nil {
						if errors.Is(err, worklease.ErrClosed) {
							return
						}
						if !errors.Is(err, worklease.ErrLeaseNotFound) {
							continue
						}
						next := current
						next.LeaseID = worklease.NewID()
						next.Capabilities = append([]string(nil), capabilities...)
						replaceLease(next)
						if _, err := controller.StartOrRenew(pulseCtx, next); err != nil {
							if errors.Is(err, worklease.ErrClosed) {
								return
							}
							continue
						}
						statusSequence++
						_, _, _ = controller.UpdateStatus(pulseCtx, participantID, next.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
							Sequence: statusSequence, Phase: apitypes.ParticipantWorkPhaseWorking,
							Capabilities: append([]string(nil), capabilities...),
						})
						if localStop.Load() {
							stopCtx, cancelStop := context.WithTimeout(context.WithoutCancel(pulseCtx), participantTurnStopTimeout)
							if _, err := controller.RequestStop(stopCtx, participantID, apitypes.ParticipantWorkStopRequest{
								RoomID: next.RoomID, RequestID: next.RequestID, LeaseID: next.LeaseID,
							}); err != nil {
								slog.Debug("could not mark rotated Relay work lease stopped", "room_id", next.RoomID, "error", err)
							}
							cancelStop()
						}
					}
				}
			}
		}()
	}
	if len(participants) == 0 {
		return func(bool) {}
	}
	return func(cancelled bool) {
		for _, participant := range participants {
			stopPulse := participant.stopPulse
			done := participant.done
			if stopPulse != nil {
				stopPulse()
			}
			if done != nil {
				<-done
			}
			defer participant.unregister()
			outcome := apitypes.ParticipantWorkOutcomeReleased
			if cancelled && localStop.Load() {
				outcome = apitypes.ParticipantWorkOutcomeStopped
			}
			participant.finished.Store(true)
			current := participant.current()
			if outcome == apitypes.ParticipantWorkOutcomeStopped {
				stopCtx, cancelStop := context.WithTimeout(context.Background(), participantTurnStopTimeout)
				if _, err := controller.RequestStop(stopCtx, participant.participantID, apitypes.ParticipantWorkStopRequest{
					RoomID: current.RoomID, RequestID: current.RequestID, LeaseID: current.LeaseID,
				}); err != nil {
					slog.Debug("could not mark Relay work stop before finish", "room_id", current.RoomID, "error", err)
				}
				cancelStop()
			}
			if err := controller.Finish(context.Background(), participant.participantID, current.LeaseID, outcome); err != nil {
				slog.Debug("could not release Relay work lease", "room_id", current.RoomID, "error", err)
			}
		}
	}
}
