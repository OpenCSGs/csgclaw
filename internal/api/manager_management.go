package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"csgclaw/internal/activity"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apiclient"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

func managementSlash(content string) bool {
	content = strings.TrimSpace(content)
	for _, name := range []string{
		"/创建智能体团队", "/创建智能体", "/创建房间",
		"/Create Agent Team", "/Create Agent", "/Create Room",
	} {
		suffix, ok := strings.CutPrefix(content, name)
		if ok && (suffix == "" || strings.TrimLeftFunc(suffix, unicode.IsSpace) != suffix) {
			return true
		}
	}
	return false
}

func (h *Handler) managerDirectRoom(room im.Room, humanID string) bool {
	if h.im == nil || !room.IsDirect || room.CloudAgent != nil || len(room.Members) != 2 || !slices.Contains(room.Members, humanID) {
		return false
	}
	human, ok := h.im.User(humanID)
	if !ok || (human.Role != "admin" && human.Role != "human" && human.Role != "user") {
		return false
	}
	for _, member := range room.Members {
		if member == humanID {
			continue
		}
		user, ok := h.im.User(member)
		return ok && user.Role == agent.RoleManager
	}
	return false
}

func (h *Handler) activeManagerDirectWork(agentID string) (apitypes.ParticipantWorkUpdate, bool) {
	reader, ok := h.participantWork.(interface {
		ActiveWorkForParticipant(string) []apitypes.ParticipantWorkUpdate
	})
	if !ok || h.im == nil {
		return apitypes.ParticipantWorkUpdate{}, false
	}
	var active apitypes.ParticipantWorkUpdate
	for _, work := range reader.ActiveWorkForParticipant(h.agentPlatformParticipant(agentID)) {
		if work.Kind != apitypes.ParticipantWorkKindAgentTurn {
			continue
		}
		if active.RequestID != "" && (active.RequestID != work.RequestID || active.RoomID != work.RoomID || active.ThreadRootID != work.ThreadRootID) {
			return apitypes.ParticipantWorkUpdate{}, false
		}
		active = work
	}
	room, ok := h.im.Room(active.RoomID)
	return active, ok && active.RequestID != "" && active.ThreadRootID == "" &&
		h.agentPlatformRoom(agentID, room.ID) && h.managerDirectRoom(room, h.im.CurrentUserID())
}

func (h *Handler) managerDeletionConfirmed(r *http.Request, agentID string, work apitypes.ParticipantWorkUpdate, questionID string) bool {
	// A detached question resumes with a synthetic source ID set by the channel,
	// so a plain user message or a confirmation from a different turn cannot work.
	id, continued := strings.CutPrefix(work.RequestID, "structured-user-input-")
	if !continued || id == "" || h.userInputResponder == nil {
		return false
	}
	if supplied := r.Header.Get(apiclient.DeletionConfirmationHeader); supplied != "" && supplied != id {
		return false
	}
	snapshot, ok := h.userInputResponder.Get(id)
	if !ok || snapshot.Status != activity.UserInputStatusAnswered || snapshot.RoomID != work.RoomID ||
		snapshot.ThreadRootID != "" || snapshot.ResponderID != h.im.CurrentUserID() ||
		snapshot.ResolvedAt == nil || time.Since(*snapshot.ResolvedAt) > 10*time.Minute ||
		!h.participantBridgeTargetForRoomMember(h.agentPlatformParticipant(agentID)).matches(snapshot.RequesterID) {
		return false
	}
	answer := snapshot.Answers[questionID]
	if !answer.Answered || answer.Skipped || answer.Secret {
		return false
	}
	kind, resourceID, ok := strings.Cut(questionID, ":")
	if !ok || resourceID == "" {
		return false
	}
	if kind == "delete-publication" {
		return answer.OptionLabel == "" && (answer.Text == "确认撤下 "+resourceID || answer.Text == "Confirm unpublish "+resourceID)
	}
	if answer.OptionLabel != "" {
		return answer.OptionLabel == "Confirm deletion" || answer.OptionLabel == "确认删除"
	}
	return answer.Text == "确认删除 "+resourceID || answer.Text == "Confirm deletion "+resourceID
}

func (h *Handler) authorizeManagerManagement(r *http.Request, managerID string, parts []string) bool {
	work, ok := h.activeManagerDirectWork(managerID)
	if !ok || (r.Method != http.MethodGet && h.connectorReadOnlyAgent(managerID)) {
		return false
	}
	method := r.Method
	switch parts[0] {
	case "channels":
		if len(parts) != 3 || parts[1] != "csgclaw" || method != http.MethodPost {
			return false
		}
		human := h.im.CurrentUserID()
		switch parts[2] {
		case "rooms":
			payload, ok := platformRequestBody(r)
			if !ok {
				return false
			}
			requested := platformText(payload, "creator_id")
			if requested != "" && h.resolveCSGClawParticipantUserID(requested) != human {
				return false
			}
			payload["creator_id"] = human
			if id := platformText(payload, "client_request_id"); id != "" {
				payload["client_request_id"] = managerRoomRequestPrefix(work) + id
			}
			setPlatformRequestBody(r, payload)
			return true
		case "messages":
			payload, ok := platformRequestBody(r)
			if !ok {
				return false
			}
			room, ok := h.im.Room(platformText(payload, "room_id"))
			if !ok || room.CreatedBy != human ||
				!strings.HasPrefix(room.ClientRequestID, managerRoomRequestPrefix(work)) ||
				platformText(payload, "client_message_id") != room.ClientRequestID+":first" ||
				payload["relates_to"] != nil || payload["mention_id"] != nil ||
				!managerCanSendInitialMessage(room) {
				return false
			}
			payload["sender_id"] = human
			setPlatformRequestBody(r, payload)
			*r = *r.WithContext(context.WithValue(r.Context(), managerInitialMessageKey{}, true))
			return true
		}
		return false
	case "agents":
		if len(parts) < 2 {
			return false
		}
		target, ok := h.svc.Agent(parts[1])
		if !ok {
			return false
		}
		if target.Role != agent.RoleWorker {
			return len(parts) == 2 && method == http.MethodGet && target.ID == managerID
		}
		if len(parts) == 2 {
			return method == http.MethodGet || method == http.MethodPatch
		}
		if len(parts) == 3 {
			switch parts[2] {
			case "relay":
				switch method {
				case http.MethodGet:
					return true
				case http.MethodPost:
					// The Manager publishes through the current account, with no custom Relay configuration.
					payload, ok := platformRequestBody(r)
					return ok && len(payload) == 0
				case http.MethodDelete:
					return h.managerDeletionConfirmed(r, managerID, work, "delete-publication:"+target.ID)
				}
				return false
			case "archive-impact", "skill-summaries":
				return method == http.MethodGet
			case "mcp-servers":
				// The summary contains names and enabled state, without connector secrets.
				if method != http.MethodGet {
					return false
				}
				query := r.URL.Query()
				query.Set("summary", "true")
				r.URL.RawQuery = query.Encode()
				return true
			case "archive", "restore", "start", "stop", "skills:batchAdd", "mcp-servers:batchAdd", "mcp-servers:batchDelete":
				return method == http.MethodPost
			case "instructions":
				return method == http.MethodGet || method == http.MethodPut
			case "connectors":
				if method == http.MethodGet {
					return true
				}
				payload, ok := platformRequestBody(r)
				return method == http.MethodPost && ok && platformText(payload, "resource_id") != "" &&
					len(payload) <= 2 && (len(payload) == 1 || payload["connect"] == true)
			}
		}
		if len(parts) == 4 {
			if parts[2] == "skills" {
				return method == http.MethodDelete
			}
			if parts[2] == "connectors" {
				if method == http.MethodGet || method == http.MethodDelete {
					return true
				}
				payload, ok := platformRequestBody(r)
				return method == http.MethodPatch && ok && len(payload) == 1 && (payload["enabled"] == true || payload["enabled"] == false)
			}
		}
		if len(parts) == 5 && parts[2] == "connectors" && parts[3] == "scion" && parts[4] == "repository" {
			payload, ok := platformRequestBody(r)
			return method == http.MethodPost && ok && len(payload) == 2 &&
				platformText(payload, "resource_id") != "" && platformText(payload, "repository") != ""
		}
		return len(parts) == 5 && parts[4] == "enabled" && (parts[2] == "skills" || parts[2] == "mcp-servers") && method == http.MethodPut
	case "teams":
		if len(parts) == 1 {
			return method == http.MethodPost
		}
		if len(parts) == 2 && parts[1] != "tasks" {
			if method == http.MethodDelete {
				return h.managerDeletionConfirmed(r, managerID, work, "delete-team:"+parts[1])
			}
			return method == http.MethodGet || method == http.MethodPatch
		}
	case "hub":
		if len(parts) < 2 || parts[1] != "templates" {
			return false
		}
		if len(parts) == 2 {
			return method == http.MethodPost
		}
		if len(parts) == 3 && method == http.MethodDelete && strings.HasPrefix(parts[2], "local.") {
			return h.managerDeletionConfirmed(r, managerID, work, "delete-template:"+parts[2])
		}
	case "skills":
		return len(parts) == 1 && method == http.MethodGet
	case "skills:upload", "skills:install":
		return len(parts) == 1 && method == http.MethodPost
	case "mcp-servers":
		if len(parts) != 1 || method != http.MethodGet {
			return false
		}
		query := r.URL.Query()
		query.Set("summary", "true")
		r.URL.RawQuery = query.Encode()
		return true
	case "knowledge-bases":
		return len(parts) == 2 && parts[1] == "remote" && method == http.MethodGet
	case "connectors":
		return len(parts) == 2 && parts[1] == "resources" && method == http.MethodGet
	case "relay":
		if len(parts) == 2 {
			return (parts[1] == "favorites" && (method == http.MethodGet || method == http.MethodPut)) ||
				(parts[1] == "agents" && method == http.MethodGet)
		}
		return method == http.MethodGet && len(parts) == 4 && parts[1] == "agents" &&
			(parts[3] == "profile" || parts[3] == "template" || parts[3] == "resources")
	}
	return false
}

func managerCanSendInitialMessage(room im.Room) bool {
	for _, message := range room.Messages {
		if message.Kind != im.MessageKindEvent {
			return message.ClientMessageID == room.ClientRequestID+":first"
		}
	}
	return true
}

type managerInitialMessageKey struct{}

func managerRoomRequestPrefix(work apitypes.ParticipantWorkUpdate) string {
	digest := sha256.Sum256([]byte(work.RoomID + "\x00" + work.RequestID))
	return fmt.Sprintf("manager-task-%x:", digest[:12])
}
