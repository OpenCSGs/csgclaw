package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/im"
)

type appAgentContextKey struct{}

// ValidateAgentAccessToken authenticates a runtime at the desktop listener.
// It grants no route permissions; the API still checks Agent and resource scope.
func (h *Handler) ValidateAgentAccessToken(token string) bool {
	_, ok := h.agentForAuthorization("Bearer " + token)
	return ok
}

func (h *Handler) agentForAuthorization(header string) (string, bool) {
	owner, ok := h.svc.(interface{ AgentIDForAccessToken(string) (string, bool) })
	if !ok || !strings.HasPrefix(header, "Bearer ") {
		return "", false
	}
	id, valid := owner.AgentIDForAccessToken(strings.TrimPrefix(header, "Bearer "))
	if valid {
		if selected, exists := h.svc.Agent(id); !exists || selected.ArchivedAt != nil {
			return "", false
		}
	}
	return id, valid
}

func (h *Handler) authorizesAgentToken(agentID, header string) bool {
	owner, ok := h.svc.(interface{ AuthorizesAgentAccessToken(string, string) bool })
	if !ok {
		return false
	}
	if selected, exists := h.svc.Agent(agentID); !exists || selected.ArchivedAt != nil {
		return false
	}
	return strings.HasPrefix(header, "Bearer ") && owner.AuthorizesAgentAccessToken(agentID, strings.TrimPrefix(header, "Bearer "))
}

func (h *Handler) authorizeAppPlatformRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.apps == nil {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		if agentID, ok := h.agentForAuthorization(r.Header.Get("Authorization")); ok {
			if !h.authorizeAgentPlatformRoute(r, agentID) {
				writeCodedAPIError(w, http.StatusForbidden, "agent_access_denied", "Agent cannot access this resource")
				return
			}
			a, _ := h.svc.Agent(agentID)
			r.Header.Set("X-CSGClaw-Caller-Agent", agent.ParticipantIDForAgent(a.Name, a.ID))
			r = r.WithContext(context.WithValue(r.Context(), appAgentContextKey{}, agentID))
			next.ServeHTTP(w, r)
			return
		}
		// Apps use the existing personal-service access policy. Agent credentials
		// are handled above and never gain management permissions from NoAuth.
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer agent.") {
			writeCodedAPIError(w, http.StatusUnauthorized, "unauthorized", "Invalid Agent credential")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func appRequestAgentID(r *http.Request) string {
	id, _ := r.Context().Value(appAgentContextKey{}).(string)
	return id
}

func (h *Handler) agentPlatformParticipant(agentID string) string {
	a, ok := h.svc.Agent(agentID)
	if !ok {
		return ""
	}
	return agent.ParticipantIDForAgent(a.Name, a.ID)
}

func (h *Handler) agentPlatformManager(agentID string) bool {
	a, ok := h.svc.Agent(agentID)
	return ok && a.Role == agent.RoleManager
}

func (h *Handler) agentPlatformRoom(agentID, roomID string) bool {
	if h.im == nil {
		return false
	}
	room, ok := h.im.Room(roomID)
	if !ok {
		return false
	}
	actor := h.participantBridgeTargetForRoomMember(h.agentPlatformParticipant(agentID))
	for _, member := range room.Members {
		if actor.matches(member) {
			return true
		}
	}
	return false
}

// Only legacy runtime routes with an explicit, checkable resource scope remain
// available. User administration follows the existing service access policy.
func (h *Handler) authorizeAgentPlatformRoute(r *http.Request, agentID string) bool {
	p := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
	parts := strings.Split(p, "/")
	if h.agentPlatformManager(agentID) && h.authorizeManagerManagement(r, agentID, parts) {
		return true
	}
	if parts[0] == "scheduled-tasks" {
		return h.authorizeAgentScheduledTaskRoute(r, agentID, parts)
	}
	if h.agentPlatformManager(agentID) && managerSkillRoute(r) {
		return true
	}
	if parts[0] == "agent-tasks" || parts[0] == "teams" {
		return h.authorizeAgentTaskRoute(r, agentID, parts)
	}
	if len(parts) == 2 && parts[0] == "tasks" && r.Method == http.MethodGet {
		return h.authorizeAgentTaskLookup(agentID, parts[1])
	}
	if len(parts) >= 3 && parts[0] == "agents" {
		if agent.CanonicalID(parts[1]) != agent.CanonicalID(agentID) {
			return false
		}
		return (len(parts) >= 6 && parts[2] == "tasks" && parts[4] == "llm" && h.agentPlatformRoom(agentID, parts[3])) || parts[2] == "llm" || (len(parts) == 3 && parts[2] == "mcp") || (r.Method == http.MethodGet && len(parts) == 3 && parts[2] == "connectors")
	}
	if p == "connectors/catalog" && r.Method == http.MethodGet {
		return true
	}
	if (len(parts) == 3 || len(parts) == 4) && parts[0] == "rooms" && parts[2] == "attachments" && (r.Method == http.MethodGet || (len(parts) == 4 && r.Method == http.MethodDelete)) {
		return h.agentPlatformRoom(agentID, parts[1])
	}
	if len(parts) >= 3 && parts[0] == "rooms" && parts[2] == "tasks" {
		return h.agentPlatformRoom(agentID, parts[1])
	}
	if len(parts) == 3 && parts[0] == "rooms" && parts[2] == "task-context" && r.Method == http.MethodGet {
		return h.agentPlatformRoom(agentID, parts[1])
	}
	if p == "messages/unread" || p == "channels/csgclaw/messages/unread" {
		if r.Method != http.MethodGet {
			return false
		}
		query := r.URL.Query()
		target := map[string]any{"room_id": query.Get("room_id"), "thread_root_id": query.Get("thread_root_id")}
		if err := h.scopeUnboundAutonomousMessage(agentID, "messages_read", target); err != nil {
			return false
		}
		roomID := platformText(target, "room_id")
		if !h.agentPlatformRoom(agentID, roomID) {
			return false
		}
		query.Set("room_id", roomID)
		query.Set("thread_root_id", platformText(target, "thread_root_id"))
		r.URL.RawQuery = query.Encode()
		return true
	}
	if p == "messages/unread/ack" || p == "channels/csgclaw/messages/unread/ack" {
		if r.Method != http.MethodPost {
			return false
		}
		payload, ok := platformRequestBody(r)
		if !ok {
			return false
		}
		if err := h.scopeUnboundAutonomousMessage(agentID, "messages_ack", payload); err != nil {
			return false
		}
		roomID := platformText(payload, "room_id")
		actorID, _ := payload["participant_id"].(string)
		actor := h.participantBridgeTargetForRoomMember(h.agentPlatformParticipant(agentID))
		if (actorID != "" && !actor.matches(actorID)) || !h.agentPlatformRoom(agentID, roomID) {
			return false
		}
		setPlatformRequestBody(r, payload)
		return true
	}
	if p == "messages" || p == "channels/csgclaw/messages" {
		if r.Method == http.MethodGet {
			return h.agentPlatformRoom(agentID, r.URL.Query().Get("room_id"))
		}
		if r.Method == http.MethodPost {
			payload, ok := platformRequestBody(r)
			if !ok {
				return false
			}
			sender, _ := payload["sender_id"].(string)
			actor := h.participantBridgeTargetForRoomMember(h.agentPlatformParticipant(agentID))
			if sender != "" && !actor.matches(sender) {
				return false
			}
			target := map[string]any{"room_id": payload["room_id"], "mention_id": payload["mention_id"], "content": payload["content"]}
			relation, _ := payload["relates_to"].(map[string]any)
			if platformText(relation, "rel_type") == im.RelationTypeThread {
				target["thread_root_id"] = relation["event_id"]
			}
			if err := h.scopeUnboundAutonomousMessage(agentID, "message_send", target); err != nil {
				return false
			}
			roomID := platformText(target, "room_id")
			payload["room_id"] = roomID
			if relation == nil || platformText(relation, "rel_type") == im.RelationTypeThread {
				if thread := platformText(target, "thread_root_id"); thread != "" {
					payload["relates_to"] = map[string]string{"rel_type": im.RelationTypeThread, "event_id": thread}
				} else if platformText(relation, "event_id") != "" {
					// Scion may redirect a valid topic reply to the human in main chat.
					delete(payload, "relates_to")
				}
			}
			payload["sender_id"] = actor.bridgeID
			setPlatformRequestBody(r, payload)
			return h.agentPlatformRoom(agentID, roomID)
		}
	}
	if h.agentPlatformManager(agentID) && r.Method == http.MethodGet {
		return p == "agents" || p == "hub/templates" || p == "channels/csgclaw/participants" || p == "channels/feishu/participants"
	}
	return false
}

// The Manager's scheduling CLI manages workspace schedules on the user's behalf.
// Admit only its context/list/create/update operations with the scoped runtime
// credential; workers and read-only runtimes cannot gain write access.
func (h *Handler) authorizeAgentScheduledTaskRoute(r *http.Request, agentID string, parts []string) bool {
	if !h.agentPlatformManager(agentID) {
		return false
	}
	if r.Method != http.MethodGet && h.connectorReadOnlyAgent(agentID) {
		return false
	}
	if len(parts) == 1 {
		return r.Method == http.MethodGet || r.Method == http.MethodPost
	}
	if len(parts) == 2 {
		if parts[1] == "context" {
			return r.Method == http.MethodGet
		}
		return parts[1] != "" && r.Method == http.MethodPatch
	}
	return false
}

// managerSkillRoute preserves the existing Agent Creator and Feishu Skills'
// CLI workflows without granting App administration or another Agent's MCP.
func managerSkillRoute(r *http.Request) bool {
	method := r.Method
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/"), "/"), "/")
	if len(parts) == 3 && parts[0] == "hub" && parts[1] == "templates" {
		return method == http.MethodGet
	}
	if len(parts) == 3 && parts[0] == "agents" {
		return method == http.MethodPost && (parts[2] == "recreate" || parts[2] == "bindings:apply")
	}
	if len(parts) < 3 || parts[0] != "channels" || (parts[1] != "csgclaw" && parts[1] != "feishu") {
		return false
	}
	switch parts[2] {
	case "participants":
		return (len(parts) == 3 && (method == http.MethodGet || method == http.MethodPost)) ||
			(len(parts) == 4 && (method == http.MethodGet || method == http.MethodPatch))
	case "rooms":
		return (len(parts) == 3 && (method == http.MethodGet || method == http.MethodPost)) ||
			(len(parts) == 5 && parts[4] == "members" && method == http.MethodPost)
	}
	return false
}

func platformRequestBody(r *http.Request) (map[string]any, bool) {
	if r.Body == nil {
		return map[string]any{}, true
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024+1))
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil || len(raw) > 1024*1024 {
		return nil, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, true
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil || payload == nil {
		return nil, false
	}
	return payload, true
}

func setPlatformRequestBody(r *http.Request, payload map[string]any) {
	raw, _ := json.Marshal(payload)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
}
