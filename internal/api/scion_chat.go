package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/relay"
	"csgclaw/internal/scionworker"
	"csgclaw/internal/taskconfig"
)

const (
	scionChatTargetKey  = "scion_chat_target"
	scionChatOwnerKey   = "scion_chat_owner"
	scionChatTaskKey    = "scion_chat_task_id"
	scionChatUserPrefix = "user-scion-"
)

func (h *Handler) prepareScionChat(ctx context.Context, req *apitypes.CreateRoomRequest) error {
	ref := req.CloudAgent
	if h.im == nil || h.relayContext == nil || !agentSessionIDPattern.MatchString(ref.AgentID) || ref.Repository != "" && !scionRepoPath.MatchString(ref.Repository) {
		return errors.New("invalid Scion chat target")
	}
	var local *taskconfig.Config
	if req.Configuration != nil && req.Configuration.WorkspaceDir != "" {
		if ref.Repository != "" || req.Configuration.DriveID != "" {
			return errors.New("choose one working directory")
		}
		path, err := taskconfig.ValidateWorkspaceDir(req.Configuration.WorkspaceDir)
		if err != nil {
			return err
		}
		local = &taskconfig.Config{WorkspaceDir: path}
	}
	_, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return err
	}
	c, err := h.connectScion(ctx, apitypes.Room{ScionRepository: ref.Repository})
	if err != nil {
		return err
	}
	defer c.Close()
	agents, err := registryAgents(ctx, c, ref.Repository)
	if err != nil {
		return err
	}
	for _, a := range agents {
		if a.ID != ref.AgentID || !a.available() || ref.Repository != "" && a.Scope.Mode == "no_repo" {
			continue
		}
		user, err := h.ensureScionChatUser(a.ID, a.DisplayName, a.Description)
		if err != nil {
			return err
		}
		prepareCloudRoom(req, apitypes.CloudAgentReference{Provider: "scion", AgentID: a.ID, Repository: ref.Repository, Owner: account.Subject}, user)
		req.Configuration = local
		return nil
	}
	return errors.New("Scion agent unavailable for this repository")
}

func (h *Handler) ensureScionChatUser(id, name, description string) (im.User, error) {
	uid := scionChatUserPrefix + id
	if user, ok := h.im.User(uid); ok {
		if user.ID != uid || user.Role != "cloud" {
			return im.User{}, errors.New("invalid Scion chat identity")
		}
		return user, nil
	}
	suffix := fmt.Sprintf("-Scion-%x", sha256.Sum256([]byte(id)))[:15]
	return h.ensureCloudChatUser(uid, name, suffix, description, "")
}

// A group message is an explicit invocation only when the current user
// addresses a registered room member. Ordinary messages stay in the room.
func (h *Handler) handleScionMention(w http.ResponseWriter, r *http.Request, room im.Room, req im.CreateMessageRequest, hasReferences bool) bool {
	ids := im.MentionTagUserIDs(req.Content)
	if req.MentionID != "" && !slices.Contains(ids, req.MentionID) {
		ids = append(ids, req.MentionID)
	}
	var target string
	for _, id := range ids {
		if strings.HasPrefix(id, scionChatUserPrefix) {
			target = strings.TrimPrefix(id, scionChatUserPrefix)
			break
		}
	}
	if target == "" {
		return false
	}
	if !scionRegistryUser(w, r) {
		return true
	}
	if len(ids) != 1 || hasReferences || len(req.Attachments) > 0 || req.RelatesTo != nil || req.ResolveAttachments != nil || strings.TrimSpace(req.Content) == "" {
		http.Error(w, "address one Scion member with a text message", 400)
		return true
	}
	sender := h.im.ResolveUserID(req.SenderID)
	if sender != h.im.CurrentUserID() || !slices.Contains(room.Members, sender) || !h.acceptsScionRemoteMembers(room) {
		http.Error(w, "active Scion membership required", 403)
		return true
	}
	_, account, err := h.activeScionAccount(r.Context())
	if err != nil {
		scionRegistryError(w, err)
		return true
	}
	h.cloudTaskMu.Lock()
	defer h.cloudTaskMu.Unlock()
	live, ok := h.im.RoomHeader(room.ID)
	member := remoteMember(live, "scion_remote:"+target)
	if !ok || live.Archived || member.AgentID != target || live.ScionRepository != room.ScionRepository || !slices.Contains(live.Members, sender) {
		http.Error(w, "Scion member unavailable", 409)
		return true
	}
	if _, err := h.ensureScionChatUser(member.AgentID, member.Name, ""); err != nil {
		scionRegistryError(w, err)
		return true
	}
	req.SenderID = sender
	req.Metadata = map[string]any{scionChatTargetKey: member.AgentID, scionChatOwnerKey: account.Subject}
	message, created, err := h.im.CreateMessageOnce(req)
	if err != nil {
		writeAPIError(w, err, 400)
		return true
	}
	if created {
		h.publishMessageCreatedEvent(room.ID, sender, message, true)
	}
	h.startCloudTaskLocked(room.ID)
	writeJSON(w, http.StatusCreated, relayViewerFor(r).message(message))
	return true
}

func scionChatPendingFor(room im.Room, id string) bool {
	for _, message := range room.Messages {
		if message.Metadata[scionChatTargetKey] == id && !slices.ContainsFunc(room.Messages, func(reply im.Message) bool {
			return reply.ClientMessageID == "relay-reply:"+message.ID && reply.SenderID == scionChatUserPrefix+id
		}) {
			return true
		}
	}
	return false
}

func pendingScionMention(room im.Room) (im.Message, *apitypes.CloudAgentReference, bool) {
	if len(room.ScionRemoteMembers) == 0 {
		return im.Message{}, nil, false
	}
	replied := make(map[string]string)
	for _, m := range room.Messages {
		if strings.HasPrefix(m.SenderID, scionChatUserPrefix) && m.ClientMessageID != "" {
			replied[m.ClientMessageID] = m.SenderID
		}
	}
	for _, m := range room.Messages {
		id, _ := m.Metadata[scionChatTargetKey].(string)
		owner, _ := m.Metadata[scionChatOwnerKey].(string)
		if id == "" || owner == "" || replied["relay-reply:"+m.ID] == scionChatUserPrefix+id {
			continue
		}
		if remoteMember(room, "scion_remote:"+id).AgentID == id {
			return m, &apitypes.CloudAgentReference{Provider: "scion", AgentID: id, UserID: scionChatUserPrefix + id, Repository: room.ScionRepository, Owner: owner}, true
		}
	}
	return im.Message{}, nil, false
}

// Scion invokes independent tasks. Carry only completed exchanges with
// this target in this room, keeping unrelated discussions and files local.
func scionChatPrompt(room im.Room, message im.Message) string {
	ref := room.CloudAgent
	replies := map[string]string{}
	for _, m := range room.Messages {
		if m.SenderID == ref.UserID && m.Metadata["relay_response_id"] != nil {
			replies[m.ClientMessageID] = m.Content
		}
	}
	var turns []string
	remaining := 16 << 10
	for i := slices.IndexFunc(room.Messages, func(m im.Message) bool { return m.ID == message.ID }) - 1; i >= 0; i-- {
		prior := room.Messages[i]
		if prior.SenderID != message.SenderID || prior.Kind == im.MessageKindEvent || !room.IsDirect && prior.Metadata[scionChatTargetKey] != ref.AgentID {
			continue
		}
		answer, ok := replies["relay-reply:"+prior.ID]
		if !ok || len(prior.Content)+len(answer) > remaining {
			continue
		}
		pair, _ := json.Marshal(map[string]string{"user": prior.Content, "agent": answer})
		if len(pair)+1 > remaining {
			break
		}
		remaining -= len(pair) + 1
		turns = append(turns, string(pair))
	}
	if len(turns) == 0 {
		return message.Content
	}
	slices.Reverse(turns)
	return "Use these previous messages for context. Answer only the current request.\n[" + strings.Join(turns, ",") + "]\nCurrent message:\n" + message.Content
}

func (h *Handler) awaitScionChat(ctx context.Context, room im.Room, message im.Message) (relay.Response, error) {
	ref := room.CloudAgent
	_, account, err := h.activeScionAccount(ctx)
	if err != nil || account.Subject != ref.Owner {
		return relay.Response{}, errScionAccountRequired
	}
	id, _ := message.Metadata[scionChatTaskKey].(string)
	if id == "" {
		// A group mention may be a chat-only participant. Bind the invocation
		// to the repository only after checking the current eligibility.
		repo := ref.Repository
		if !room.IsDirect && repo != "" {
			eligible, err := h.scionMemberEligible(ctx, repo, ref.AgentID)
			if err != nil {
				return relay.Response{}, err
			}
			if !eligible {
				repo = ""
			}
		}
		c, err := h.connectScion(ctx, apitypes.Room{ScionRepository: repo})
		if err != nil {
			return relay.Response{}, err
		}
		args := map[string]any{"agent": ref.AgentID, "async_mode": true, "idempotency_key": scionKey(room.ID, message.ID, 1), "max_action": "read", "prompt": scionChatPrompt(room, message), "timeout_ms": 1800000}
		var dispatched scionDispatchResult
		err = c.Call(ctx, "agent_registry_invoke", args, &dispatched)
		c.Close()
		if err != nil {
			return relay.Response{}, err
		}
		id = dispatched.taskID()
		if !agentSessionIDPattern.MatchString(id) {
			return relay.Response{}, errCloudTaskResultUnavailable
		}
		if message.Metadata == nil {
			message.Metadata = map[string]any{}
		}
		message.Metadata[scionChatTaskKey] = id
		if err := retryCloudTaskWrite(ctx, func() error {
			_, err := h.im.UpdateDeliveredMessageMetadata(room.ID, message.ID, message.SenderID, message.Metadata)
			return err
		}); err != nil {
			return relay.Response{}, errCloudTaskPersistence
		}
	}
	deadline := message.CreatedAt.Add(time.Hour)
	if message.CreatedAt.IsZero() {
		deadline = time.Now().Add(time.Hour)
	}
	for {
		result, err := h.scionChatStatus(ctx, id)
		if err == nil {
			switch result.State {
			case "cancelled", "canceled":
				return relay.Response{Status: "cancelled"}, nil
			case "failed", "timed_out", "timeout", "expired":
				return relay.Response{}, errors.New("Scion chat failed")
			case "completed", "succeeded", "success":
				raw := result.Output
				if len(raw) == 0 || string(raw) == "null" {
					raw = result.OutputJSON
				}
				if len(raw) > scionworker.MaxOutput || len(raw) == 0 || string(raw) == "null" {
					return relay.Response{}, errCloudTaskResultUnavailable
				}
				text := scionChatText(raw)
				return relay.Response{ID: id, Status: "completed", Output: []relay.Output{{Content: []relay.Content{{Type: "output_text", Text: text}}}}}, nil
			}
		}
		if time.Now().After(deadline) {
			return relay.Response{}, errCloudTaskResultUnavailable
		}
		select {
		case <-ctx.Done():
			return relay.Response{}, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// The stdio worker wraps plain text in an output object. Other registered
// agents may return a JSON string or a structured result.
func scionChatText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = json.RawMessage(text)
	}
	var wrapped struct {
		Output string `json:"output"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Output != "" {
		return wrapped.Output
	}
	return string(raw)
}

func (h *Handler) scionChatStatus(ctx context.Context, id string) (scionDispatchResult, error) {
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		return scionDispatchResult{}, err
	}
	defer c.Close()
	var result scionDispatchResult
	if err := c.Call(ctx, "agent_task_get", map[string]any{"task_id": id}, &result); err != nil {
		return scionDispatchResult{}, err
	}
	result = result.resolved()
	if result.ID != id {
		return scionDispatchResult{}, errCloudTaskResultUnavailable
	}
	return result, nil
}
