package api

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/im"
	"csgclaw/internal/relay"
	"csgclaw/internal/taskconfig"
)

type agentSessionRelayTurn struct {
	ResponseID    string `json:"response_id"`
	ExecutionMode string `json:"execution_mode"`
}

func (h *Handler) prepareRelaySession(r *http.Request, selected agentengine.Agent, sessionID string, input *agentSessionInput) error {
	if h.im == nil || !strings.HasPrefix(sessionID, "relay-") || !agentSessionIDPattern.MatchString(input.relayTurn.ResponseID) || input.userInput {
		return fmt.Errorf("invalid internal relay session")
	}
	mode := input.relayTurn.ExecutionMode
	if mode != relay.ExecutionStandard && (mode != relay.ExecutionReadOnly || selected.Spec.Runtime.Adapter != "codex") {
		return fmt.Errorf("unsupported relay execution mode")
	}
	local := h.presentEngineAgentForRequest(r, selected)
	if local.UserID == "" {
		return fmt.Errorf("the local agent has no task participant")
	}
	var configuration *taskconfig.Config
	if mode == relay.ExecutionReadOnly {
		configuration = &taskconfig.Config{ExecutionMode: mode}
	}
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		ClientRequestID: sessionID, CreatorID: im.AdminUserID, MemberIDs: []string{local.UserID},
		Title: "AgenticHub · " + local.Name, Description: "AgenticHub",
		IsDirect: true, TaskSession: true, Configuration: configuration,
	})
	if err != nil {
		return err
	}
	input.relayRoom, input.relayAgentUserID = &room, local.UserID
	return nil
}

func (input agentSessionInput) relayRoomConfiguration() *contract.RoomConfiguration {
	if input.relayRoom == nil || input.relayTurn.ExecutionMode != relay.ExecutionReadOnly {
		return nil
	}
	// Local edits to task settings cannot relax the remote execution policy.
	return &contract.RoomConfiguration{
		RoomID: input.relayRoom.ID, Configuration: taskconfig.Config{ExecutionMode: relay.ExecutionReadOnly},
	}
}

func (h *Handler) recordRelaySessionMessage(agentID, sessionID, roomID, senderID, requestID, content string, attachments []im.MessageAttachment) error {
	if strings.TrimSpace(content) == "" && len(attachments) == 0 {
		return nil
	}
	uploads := make([]im.MessageAttachmentUpload, 0, len(attachments))
	for _, a := range attachments {
		file, err := h.im.SessionAttachmentFile(agentID, sessionID, a.ID)
		if err != nil {
			return err
		}
		uploads = append(uploads, im.MessageAttachmentUpload{
			Name: a.Name, MediaType: a.MediaType, SizeBytes: a.SizeBytes,
			Open: func() (io.ReadCloser, error) { return file.Open() },
		})
	}
	_, _, err := h.im.CreateMessageOnce(im.CreateMessageRequest{
		RoomID: roomID, SenderID: senderID, ClientMessageID: "relay:" + requestID,
		Content: content, Attachments: uploads,
	})
	return err
}
