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
)

const (
	scionChatTargetKey  = "scion_chat_target"
	scionChatOwnerKey   = "scion_chat_owner"
	scionChatTaskKey    = "scion_chat_task_id"
	scionChatUserPrefix = "user-scion-"
)

func (h *Handler) prepareScionChat(ctx context.Context, req *apitypes.CreateRoomRequest) error {
	ref := req.CloudAgent
	if h.im == nil || h.relayContext == nil || !agentSessionIDPattern.MatchString(ref.AgentID) {
		return errors.New("invalid Scion chat target")
	}
	if ref.Repository != "" || req.ScionRepository != "" || req.ScionBranch != "" ||
		req.Configuration != nil && (req.Configuration.WorkspaceDir != "" || req.Configuration.DriveID != "" || req.Configuration.ScionRepository != "") {
		return errors.New("Scion direct chats do not accept a repository or working directory")
	}
	_, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return err
	}
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		return err
	}
	defer c.Close()
	agents, err := registryAgents(ctx, c, "")
	if err != nil {
		return err
	}
	for _, a := range agents {
		if a.ID != ref.AgentID || !a.available() {
			continue
		}
		user, err := h.ensureScionChatUser(a.ID, a.DisplayName, a.Description)
		if err != nil {
			return err
		}
		prepareCloudRoom(req, apitypes.CloudAgentReference{Provider: "scion", AgentID: a.ID, Owner: account.Subject}, user)
		return nil
	}
	return errors.New("Scion agent unavailable")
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

// A user or the authenticated room coordinator can explicitly address an
// invited remote member. Resolve the address before IM expands display names.
func (h *Handler) handleScionMention(w http.ResponseWriter, r *http.Request, room im.Room, req im.CreateMessageRequest, hasReferences bool) bool {
	ids := im.MentionTagUserIDs(req.Content)
	if id, ok := strings.CutPrefix(req.MentionID, "scion_remote:"); ok {
		req.MentionID = scionChatUserPrefix + id
	}
	if req.MentionID == "" && len(ids) == 0 && strings.HasPrefix(strings.TrimSpace(req.Content), "@") {
		if id := h.im.LeadingMentionID(req.Content); strings.HasPrefix(id, scionChatUserPrefix) {
			req.MentionID = id
		}
	}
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
	if len(ids) != 1 || hasReferences || len(req.Attachments) > 0 || req.RelatesTo != nil || req.ResolveAttachments != nil || strings.TrimSpace(req.Content) == "" {
		http.Error(w, "address one Scion member with a text message", 400)
		return true
	}
	sender := h.im.ResolveUserID(req.SenderID)
	caller := appRequestAgentID(r)
	if caller == "" {
		if !scionRegistryUser(w, r) {
			return true
		}
		if sender != h.im.CurrentUserID() {
			http.Error(w, "current user required", 403)
			return true
		}
	} else if h.svc == nil || h.connectorReadOnlyAgent(caller) || sender != h.im.ResolveUserID(room.CoordinatorID) ||
		!h.participantBridgeTargetForRoomMember(h.agentPlatformParticipant(caller)).matches(room.CoordinatorID) {
		http.Error(w, "only the room coordinator can address a remote Scion member on behalf of the user", 403)
		return true
	}
	if !slices.Contains(room.Members, sender) || !h.acceptsScionRemoteMembers(room) {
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
	if !ok || live.Archived || member.AgentID != target || live.ScionRepository != room.ScionRepository ||
		live.CoordinatorID != room.CoordinatorID || !slices.Contains(live.Members, sender) {
		http.Error(w, "Scion member unavailable", 409)
		return true
	}
	if _, err := h.ensureScionChatUser(member.AgentID, member.Name, ""); err != nil {
		scionRegistryError(w, err)
		return true
	}
	req.SenderID, req.MentionID = sender, scionChatUserPrefix+target
	req.Metadata = map[string]any{scionChatTargetKey: member.AgentID, scionChatOwnerKey: account.Subject}
	if caller != "" {
		if source := h.scionCoordinatorRequest(room.ID, caller); source != "" {
			req.Metadata[im.ScionRequestKey] = source
		}
	}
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

// Bind the originating human request at send time. An ambiguous or missing
// turn must not pull in unrelated messages from the room.
func (h *Handler) scionCoordinatorRequest(roomID, caller string) string {
	reader, ok := h.participantWork.(participantWorkReader)
	if !ok {
		return ""
	}
	var source string
	for _, work := range reader.ActiveWorkForParticipant(h.agentPlatformParticipant(caller)) {
		if work.RoomID != roomID || work.Kind != apitypes.ParticipantWorkKindAgentTurn || work.RequestID == "" {
			continue
		}
		if source != "" && source != work.RequestID {
			return ""
		}
		source = work.RequestID
	}
	request, _ := h.im.ScionRequester(roomID, source)
	return request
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
			return m, &apitypes.CloudAgentReference{Provider: "scion", AgentID: id, UserID: scionChatUserPrefix + id, Owner: owner}, true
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
	index := slices.IndexFunc(room.Messages, func(m im.Message) bool { return m.ID == message.ID })
	for i := index - 1; i >= 0; i-- {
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
	prompt := message.Content
	if len(turns) > 0 {
		slices.Reverse(turns)
		prompt = "Use these previous messages for context. Answer only the current request.\n[" + strings.Join(turns, ",") + "]\nCurrent message:\n" + prompt
	}
	if room.IsDirect {
		return prompt
	}
	// External workers may only receive input.prompt. Keep the collaboration
	// context with the request, separate from any task-scoped repository grant.
	senderRole := "user"
	if message.SenderID == room.CoordinatorID {
		senderRole = "coordinator"
	}
	fields := map[string]string{
		"room_id": room.ID, "room_title": room.Title, "sender_role": senderRole, "repository": room.ScionRepository,
	}
	if room.ScionBranch != "" {
		fields["branch"] = room.ScionBranch
	}
	if source, _ := message.Metadata[im.ScionRequestKey].(string); source != "" && senderRole == "coordinator" && index > 0 {
		for _, prior := range room.Messages[:index] {
			if prior.ID == source && !prior.Pending && prior.Kind == im.MessageKindMessage {
				fields["original_request"] = scionCommentExcerpt(prior.Content, 4096)
				break
			}
		}
	}
	details, _ := json.Marshal(fields)
	return prompt + "\n\n[CSGClaw Scion collaboration context]\n" + string(details) +
		"\nUse the repository as context for this request. Use only the tools and permissions available in your own runtime. Verify any requested operation and report the result or blocker in your reply."
}

func (h *Handler) awaitScionChat(ctx context.Context, room im.Room, message im.Message) (relay.Response, error) {
	ref := room.CloudAgent
	_, account, err := h.activeScionAccount(ctx)
	if err != nil || account.Subject != ref.Owner {
		return relay.Response{}, errScionAccountRequired
	}
	id, _ := message.Metadata[scionChatTaskKey].(string)
	if id == "" {
		// Only older repository-bound direct chats have a repository on their
		// agent reference. Group mentions use the account endpoint.
		repo := ref.Repository
		c, err := h.connectScion(ctx, apitypes.Room{ScionRepository: repo})
		if err != nil {
			return relay.Response{}, err
		}
		args := map[string]any{"agent": ref.AgentID, "async_mode": true, "idempotency_key": scionKey(room.ID, message.ID, 1), "prompt": scionChatPrompt(room, message), "timeout_ms": 1800000}
		// Scion rejects a repository action limit on account-level invocations.
		if repo != "" {
			args["max_action"] = "read"
		}
		var dispatched scionDispatchResult
		err = c.Call(ctx, "agent_registry_invoke", args, &dispatched)
		c.Close()
		if err != nil {
			if errors.Is(err, errScionInvokeDenied) {
				return relay.Response{}, err
			}
			// A lost response can also leave the caller without a task ID.
			return relay.Response{}, errCloudTaskResultUnavailable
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
		started := time.Now()
		result, err := h.scionChatStatus(ctx, id, ref.Repository == "")
		if err == nil {
			switch result.State {
			case "cancelled", "canceled":
				return relay.Response{Status: "cancelled"}, nil
			case "failed", "timed_out", "timeout", "expired":
				return relay.Response{ID: id, Status: "failed", Error: &relay.ProtocolError{Code: result.chatFailureCode()}}, nil
			case "completed", "succeeded", "success":
				raw := result.Output
				if len(raw) == 0 || string(raw) == "null" {
					raw = result.OutputJSON
				}
				if len(raw) > scionworker.MaxOutput || len(raw) == 0 || string(raw) == "null" {
					code := "scion_empty_reply"
					if len(raw) > scionworker.MaxOutput {
						code = "scion_reply_too_large"
					}
					return relay.Response{ID: id, Status: "failed", Error: &relay.ProtocolError{Code: code}}, nil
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
		case <-time.After(2*time.Second - time.Since(started)):
		}
	}
}

// Treat remote diagnostics as untrusted. Only known codes select local copy.
func (result scionDispatchResult) chatFailureCode() string {
	switch result.State {
	case "timed_out", "timeout":
		return "scion_task_timeout"
	case "expired":
		return "scion_task_expired"
	}
	switch result.ErrorCode {
	case "EXEC_FAILED":
		if code := scionworker.FailureCode(result.ErrorMessage); code != "" {
			return code
		}
		return "scion_exec_failed"
	case "DELEGATION_DENIED", "PERMISSION_DENIED":
		return "scion_invoke_denied"
	}
	return "scion_task_failed"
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

func (h *Handler) scionChatStatus(ctx context.Context, id string, wait bool) (scionDispatchResult, error) {
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		return scionDispatchResult{}, err
	}
	defer c.Close()
	if wait {
		// Leave time for the MCP transport to return the result before its HTTP timeout.
		var batch struct {
			Tasks []scionDispatchResult `json:"tasks"`
		}
		err := c.Call(ctx, "agent_task_wait", map[string]any{"task_ids": []string{id}, "timeout_ms": 15000}, &batch)
		if err == nil && len(batch.Tasks) == 1 && batch.Tasks[0].ID == id {
			task := batch.Tasks[0]
			if task.State != "failed" || task.ErrorCode != "" {
				return task, nil
			}
			// Some wait responses omit failure details. Preserve the known
			// terminal outcome even if the detailed lookup is unavailable.
			var detail scionDispatchResult
			if err := c.Call(ctx, "agent_task_get", map[string]any{"task_id": id}, &detail); err == nil {
				detail = detail.resolved()
				if detail.ID == id && detail.State == "failed" {
					return detail, nil
				}
			}
			return task, nil
		}
		if ctx.Err() != nil {
			return scionDispatchResult{}, ctx.Err()
		}
		// Older endpoints only support status lookup. Never submit the message again.
	}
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
