package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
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

type relayTurnController func(context.Context, agentruntime.TurnRef) error

func (f relayTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	return f(ctx, ref)
}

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
	lease := worklease.ParticipantWorkLease{
		LeaseID: worklease.NewID(), RoomID: input.relayRoom.ID, RequestID: requestID,
		Kind: apitypes.ParticipantWorkKindAgentTurn,
	}
	for _, participantID := range input.relayParticipantIDs {
		lease.ParticipantID = participantID
		unregister := controller.RegisterTurnController(participantID, relayTurnController(func(stopCtx context.Context, ref agentruntime.TurnRef) error {
			if ref.LeaseID != lease.LeaseID || ref.RoomID != lease.RoomID || ref.RequestID != lease.RequestID {
				return agentruntime.ErrTurnNotFound
			}
			localStop.Store(true)
			turn.cancel()
			return h.agentEngine.Conversations(turn.agentID).Cancel(stopCtx, turn.conversationKey, turn.turnID)
		}))
		if _, err := controller.StartOrRenew(ctx, lease); err != nil {
			unregister()
			continue
		}
		_, _, err := controller.UpdateStatus(ctx, participantID, lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
			Sequence: 1, Phase: apitypes.ParticipantWorkPhaseWorking,
			Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		})
		if err != nil {
			_ = controller.Stop(ctx, participantID, lease.LeaseID)
			unregister()
			return func(bool) {}
		}

		pulseCtx, stopPulse := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-pulseCtx.Done():
					return
				case <-ticker.C:
					if _, err := controller.StartOrRenew(pulseCtx, lease); err != nil {
						return
					}
				}
			}
		}()
		return func(cancelled bool) {
			stopPulse()
			<-done
			defer unregister()
			outcome := apitypes.ParticipantWorkOutcomeReleased
			if cancelled && localStop.Load() {
				outcome = apitypes.ParticipantWorkOutcomeStopped
			}
			if err := controller.Finish(context.Background(), participantID, lease.LeaseID, outcome); err != nil {
				slog.Debug("could not release Relay work lease", "room_id", lease.RoomID, "error", err)
			}
		}
	}
	return func(bool) {}
}
