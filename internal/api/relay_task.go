package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/relay"
)

func (h *Handler) prepareCloudTask(ctx context.Context, req *apitypes.CreateRoomRequest) error {
	if req.CloudAgent.Provider == "scion" {
		return h.prepareScionChat(ctx, req)
	}
	if req.CloudAgent.Provider != "" || h.relayManager == nil || h.im == nil {
		return relay.ErrChatReference
	}
	entry, err := h.relayManager.DiscoverAgent(ctx, req.CloudAgent.AgentID, req.CloudAgent.ConnectionID)
	if err != nil {
		return err
	}
	if entry.Agent.Status != "online" {
		return fmt.Errorf("cloud agent is offline")
	}
	ref := apitypes.CloudAgentReference{AgentID: entry.Agent.ID, ConnectionID: entry.ConnectionID}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(entry.ConnectionID+":"+entry.Agent.ID)))[:16]
	user, err := h.ensureCloudChatUser("relay-"+digest, entry.Agent.Name, "-cloud-"+digest[:8], entry.Agent.Description, entry.Avatar)
	if err != nil {
		return err
	}
	prepareCloudRoom(req, ref, user)
	return nil
}

func (h *Handler) ensureCloudChatUser(id, name, suffix, description, avatar string) (im.User, error) {
	display := []rune{}
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || (len(display) > 0 && (r == '-' || r == '_' || r == '.')) {
			display = append(display, r)
			if len(display) == 16 {
				break
			}
		}
	}
	if len(display) == 0 {
		display = []rune("agent")
	}
	user, _, err := h.im.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: string(display) + suffix, Description: description, Avatar: avatar, Role: "cloud", SkipDirectRoom: true})
	if err != nil {
		return im.User{}, err
	}
	h.publishUserEvent(im.EventTypeUserCreated, user)
	return user, nil
}

func prepareCloudRoom(req *apitypes.CreateRoomRequest, ref apitypes.CloudAgentReference, user im.User) {
	ref.UserID = user.ID
	req.CloudAgent = &ref
	req.MemberIDs = []string{user.ID}
	req.Type, req.IsDirect, req.TaskSession = apitypes.RoomTypeFree, true, true
	req.Configuration, req.ManagerID, req.SourceTeamID, req.CollaborationGuide = nil, "", "", ""
}

// The persisted user message is the job. A deterministic reply ID and Relay key
// make duplicate sends and restarts safe without a second queue or credential copy.
func (h *Handler) startCloudTask(roomID string) {
	h.cloudTaskMu.Lock()
	defer h.cloudTaskMu.Unlock()
	h.startCloudTaskLocked(roomID)
}

// Caller serializes this with cloud room management and message persistence.
func (h *Handler) startCloudTaskLocked(roomID string) {
	if h.cloudTasks == nil {
		h.cloudTasks = map[string]bool{}
	}
	if h.cloudTasks[roomID] || (h.relayManager == nil && h.relayContext == nil) || (h.relayContext != nil && h.relayContext.Err() != nil) {
		return
	}
	h.cloudTasks[roomID] = true
	h.cloudTaskWG.Add(1)
	go func() { defer h.cloudTaskWG.Done(); h.runCloudTask(roomID) }()
}

func cloudTaskPending(room im.Room) (im.Message, string, bool) {
	if room.CloudAgent == nil {
		message, _, pending := pendingScionMention(room)
		return message, "", pending
	}
	previous := ""
	replied := map[string]bool{}
	for _, message := range room.Messages {
		if message.SenderID == room.CloudAgent.UserID {
			replied[message.ClientMessageID] = true
			if id, ok := message.Metadata["relay_response_id"].(string); ok && id != "" {
				previous = id
			}
		}
	}
	for _, message := range room.Messages {
		if message.SenderID == room.CreatedBy && message.Kind != im.MessageKindEvent && !replied["relay-reply:"+message.ID] {
			return message, previous, true
		}
	}
	return im.Message{}, previous, false
}

// The previous successful response controls model continuity. A separate
// anchor can refer to a cancelled turn and keeps its publishing transcript.
func cloudTaskTranscriptAnchor(room im.Room, pendingID string) string {
	byMessage := make(map[string]string)
	for _, message := range room.Messages {
		if message.ID == pendingID {
			break
		}
		if id, ok := message.Metadata[cloudTaskResponseKey].(string); ok && id != "" {
			byMessage["relay-reply:"+message.ID] = id
		}
	}
	for i := len(room.Messages) - 1; i >= 0; i-- {
		reply := room.Messages[i]
		if reply.SenderID != room.CloudAgent.UserID {
			continue
		}
		if id := byMessage[reply.ClientMessageID]; id != "" {
			return id
		}
		if id, _ := reply.Metadata["relay_response_id"].(string); id != "" {
			return id
		}
	}
	return ""
}

func (h *Handler) runCloudTask(roomID string) {
	for {
		h.cloudTaskMu.Lock()
		room, found := h.im.Room(roomID)
		var message im.Message
		var previous string
		pending := false
		if found && room.CloudAgent != nil {
			message, previous, pending = cloudTaskPending(room)
		} else if found {
			message, room.CloudAgent, pending = pendingScionMention(room)
		}
		if !pending {
			delete(h.cloudTasks, roomID)
			h.cloudTaskMu.Unlock()
			return
		}
		h.cloudTaskMu.Unlock()

		parent := h.relayContext
		if parent == nil {
			parent = context.Background()
		}
		result, err := h.awaitCloudTask(parent, room, message, previous)
		if parent.Err() != nil || errors.Is(err, errCloudTaskPersistence) {
			h.cloudTaskMu.Lock()
			delete(h.cloudTasks, roomID)
			h.cloudTaskMu.Unlock()
			return
		}

		content := result.Text()
		metadata := map[string]any{}
		var attachments []im.MessageAttachmentUpload
		var releaseAttachments func()
		if err == nil && result.Status == "cancelled" {
			content = cloudTaskFailureText(room.Locale, "relay_task_cancelled")
			metadata["relay_task_cancelled"] = true
		} else if err != nil || result.Status != "completed" {
			code := "execution_failed"
			if result.Error != nil {
				if room.CloudAgent.Provider == "scion" {
					code = result.Error.Code
				}
				switch result.Error.Code {
				case "model_protocol_unsupported", "input_file_unavailable", "file_delivery_failed", "file_delivery_invalid":
					code = result.Error.Code
				case "resource_not_attached", "resource_disabled", "resource_unavailable", "invalid_resource_reference":
					code = result.Error.Code
				case "execution_interrupted", "execution_timeout", "cancellation_unconfirmed", "relay_invocation_identity_mismatch":
					code = "relay_task_result_unavailable"
				}
			}
			var remote *relay.HTTPError
			if errors.Is(err, errCloudTaskResultUnavailable) ||
				(errors.As(err, &remote) && remote.Detail.Code == "response_not_found") {
				code = "relay_task_result_unavailable"
			}
			if errors.Is(err, errCloudTaskAttachment) {
				code = "input_file_unavailable"
			}
			if errors.Is(err, relay.ErrRequestTooLarge) {
				code = "relay_task_input_too_large"
			}
			if errors.Is(err, errScionInvokeDenied) {
				code = "scion_invoke_denied"
			}
			if errors.Is(err, errScionAccountRequired) {
				code = "scion_account_required"
			}
			content = cloudTaskFailureText(room.Locale, code)
			if room.CloudAgent.Provider == "scion" && result.ID != "" {
				metadata[scionChatTaskKey] = result.ID
				label := "Scion 任务编号"
				if room.Locale == "en" {
					label = "Scion task ID"
				}
				content += "\n\n" + label + " " + result.ID
			}
			metadata["relay_error_code"] = code
			metadata["relay_task_failed"] = true
		} else {
			metadata["relay_response_id"] = result.ID
			var files []relay.File
			for _, output := range result.Output {
				for _, part := range output.Content {
					if part.Type == "output_file" && part.File != nil {
						files = append(files, *part.File)
					}
				}
			}
			if len(files) > 0 {
				attachments, releaseAttachments, err = h.cloudOutputAttachments(parent, room, files)
				if err != nil && parent.Err() == nil {
					code := "file_delivery_failed"
					if len(attachments) > 0 {
						code = "file_delivery_partial"
					}
					metadata["relay_error_code"] = code
					note := cloudTaskFailureText(room.Locale, code)
					content = strings.TrimSpace(content + "\n\n" + note)
				}
			}
			if content == "" && len(attachments) == 0 {
				content = "(empty response)"
			}
		}
		// A coordinator who sent an explicit remote request needs the reply
		// in its inbox. Human-initiated chats only publish to the room.
		mention := ""
		if room.CloudAgent.Provider == "scion" && !room.IsDirect && message.SenderID == room.CoordinatorID {
			mention = room.CoordinatorID
		}
		var reply im.Message
		var created bool
		saveErr := retryCloudTaskWrite(parent, func() error {
			var err error
			reply, created, err = h.im.CreateMessageOnce(im.CreateMessageRequest{
				RoomID: roomID, SenderID: room.CloudAgent.UserID, MentionID: mention, Content: content,
				ClientMessageID: "relay-reply:" + message.ID, Metadata: metadata, Locale: room.Locale, Attachments: attachments,
			})
			return err
		})
		if releaseAttachments != nil {
			releaseAttachments()
		}
		if saveErr != nil {
			h.cloudTaskMu.Lock()
			delete(h.cloudTasks, roomID)
			h.cloudTaskMu.Unlock()
			return
		}
		if created {
			h.publishMessageCreatedEvent(roomID, reply.SenderID, reply, room.CloudAgent.Provider == "scion" && mention == "")
		}
	}
}

// Keep the current attempt in memory while storage is unavailable. Retrying a
// write must not repeat a Relay request or regenerate its checkpoint.
func retryCloudTaskWrite(ctx context.Context, write func() error) error {
	for delay := time.Second; ; delay = min(2*delay, 30*time.Second) {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := write()
		var pathErr *os.PathError
		var linkErr *os.LinkError
		if !errors.As(err, &pathErr) && !errors.As(err, &linkErr) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// Use trusted local text instead of exposing arbitrary upstream diagnostics.
func cloudTaskFailureText(locale, code string) string {
	var en, zh string
	switch code {
	case "scion_config_invalid":
		en = "The remote Codex runtime rejected its configuration. Ask the publisher to check the runtime configuration."
		zh = "远端 Codex 启动失败，运行配置包含无法识别的字段。请联系发布者检查配置。"
	case "scion_model_missing":
		en = "The publisher has not configured a model for this agent. Ask the publisher to select a model."
		zh = "发布端尚未为这个智能体配置模型，请联系发布者选择模型。"
	case "runtime_adapter_unavailable":
		en = "The remote runtime could not start. Ask the publisher to check its startup logs."
		zh = "远端运行时启动失败，请联系发布者检查启动日志。"
	case "agent_unavailable":
		en = "The worker received the message, but the local agent was unavailable. Ask the publisher to check the agent."
		zh = "接单程序已收到消息，但发布端智能体暂时不可用。请联系发布者检查运行状态。"
	case "session_busy":
		en = "The remote agent is busy. Send again when the current turn finishes."
		zh = "远端智能体正在处理其他请求，请等它完成后再发送。"
	case "context_length_exceeded":
		en = "The message and conversation history exceed the model’s context limit. Shorten the message or start a new chat."
		zh = "消息和近期对话超出了模型的上下文长度限制，请缩短消息或新建会话。"
	case "response_timeout":
		en = "The remote agent did not reply before the response deadline. Ask the publisher to check the model connection."
		zh = "远端智能体等待模型回复超时，请联系发布者检查模型服务连接。"
	case "scion_task_timeout":
		en = "The Scion task timed out before the agent returned a result."
		zh = "Scion 任务超时，智能体未在规定时间内返回结果。"
	case "scion_task_expired":
		en = "The Scion task expired. Check the agent’s availability before sending again."
		zh = "Scion 任务已过期，请确认智能体可以接单后再发送。"
	case "scion_empty_reply":
		en = "The remote task finished without a reply. Ask the publisher to check the model output."
		zh = "远端任务已结束，但没有返回回复内容。请联系发布者检查模型输出。"
	case "scion_reply_too_large":
		en = "The remote reply exceeded the size limit. Ask for a shorter response."
		zh = "远端回复超过大小限制，请要求智能体缩短回复。"
	case "scion_exec_failed":
		en = "The remote worker failed to execute the task (EXEC_FAILED). Ask the publisher to check the task logs."
		zh = "远端接单程序执行失败（EXEC_FAILED）。请联系发布者按任务编号查看运行日志。"
	case "scion_task_failed":
		en = "Scion reported a failed task. Ask the publisher to check the task details."
		zh = "Scion 报告任务失败，请联系发布者查看任务详情。"
	case "scion_invoke_denied":
		en = "Scion denied this request. Check your account’s permission to call this agent."
		zh = "Scion 拒绝了这次调用，请检查当前账号是否有权调用该智能体。"
	case "scion_account_required":
		en = "Reconnect the Scion account used to start this conversation and try again."
		zh = "请重新连接创建此会话时使用的 Scion 账号，再试一次。"
	case "relay_task_cancelled":
		en = "The cloud agent’s turn was stopped."
		zh = "云端智能体已停止处理这条消息。"
	case "resource_not_attached", "resource_disabled", "resource_unavailable", "invalid_resource_reference":
		en = "A selected resource is no longer available. Remove or reselect the resource before sending the message again."
		zh = "所选资源已不可用，请移除或重新选择资源后再发送消息。"
	case "input_file_unavailable":
		en = "The cloud agent could not receive the input attachments."
		zh = "云端智能体未能收到输入附件。"
	case "file_delivery_partial":
		en = "Some of the cloud agent's output files could not be delivered."
		zh = "云端智能体的部分输出文件未能交付。"
	case "file_delivery_failed", "file_delivery_invalid":
		en = "The cloud agent's output files could not be delivered."
		zh = "云端智能体的输出文件未能交付。"
	case "relay_task_input_too_large":
		en = "This message exceeds the cloud task request size limit. Shorten the message and send it again."
		zh = "这条消息超过了云端任务的请求大小限制，请缩短消息后再发送。"
	case "relay_task_result_unavailable":
		en = "The result of this message could not be confirmed. Check whether it completed before sending it again."
		zh = "暂时无法确认这条消息的执行结果。请确认消息是否已执行，再决定是否重发。"
	case "model_protocol_unsupported":
		en = "The published agent's model does not support the Responses tool protocol required by its runtime. Select a compatible provider/model in the source agent's settings, then send again."
		zh = "发布端智能体的模型不支持运行时所需的 Responses 工具协议。请在本地源智能体的设置中选择支持该协议的模型服务，再重新发送。"
	default:
		en = "The cloud task could not complete. Check the cloud agent status and try again later."
		zh = "云端任务未能完成，请检查云端智能体状态后重试。"
	}
	if locale == "en" {
		return en
	}
	return zh
}

var errCloudTaskAttachment = errors.New("cloud task input attachment unavailable")
var errCloudTaskPersistence = errors.New("cloud task recovery state could not be saved")
var errCloudTaskResultUnavailable = errors.New("cloud task execution result could not be confirmed")

const (
	cloudTaskMaxInvalidPolls  = 3
	cloudTaskUnsubmittedKey   = "relay_task_unsubmitted"
	cloudTaskResponseKey      = "relay_pending_response_id"
	cloudTaskInputFilesKey    = "relay_input_files"
	cloudTaskRecoveryKey      = "relay_context_recovery_input"
	cloudTaskStartedAtKey     = "relay_task_started_at"
	cloudTaskRetryAfterKey    = "relay_task_retry_after"
	cloudTaskRecoveryStartKey = "relay_context_recovery_started_at"
	cloudTaskRecoveryRetryKey = "relay_context_recovery_after"
)

// Build a text checkpoint from successful turns in this room. Replies can be
// appended after the next user message when several messages are queued.
func cloudTaskRecoveryInput(room im.Room, message im.Message) string {
	const unavailableFiles = "Attachments from earlier turns are unavailable in this restored session. If the current request needs one of those files, ask the user to attach it again. Do not infer its contents from the conversation."
	replies := make(map[string]im.Message)
	for _, reply := range room.Messages {
		if id, _ := reply.Metadata["relay_response_id"].(string); reply.SenderID == room.CloudAgent.UserID && id != "" {
			replies[reply.ClientMessageID] = reply
		}
	}
	budget := (16 << 10) - len("[]")
	var turns []string
	hadAttachments := false
	for i := slices.IndexFunc(room.Messages, func(m im.Message) bool { return m.ID == message.ID }) - 1; i >= 0; i-- {
		prior := room.Messages[i]
		reply, ok := replies["relay-reply:"+prior.ID]
		if prior.SenderID != room.CreatedBy || prior.Kind == im.MessageKindEvent {
			continue
		}
		hadAttachments = hadAttachments || len(prior.Attachments) > 0 || len(reply.Attachments) > 0
		if !ok || len(prior.Content)+len(reply.Content) >= budget {
			continue
		}
		turn, _ := json.Marshal(struct {
			User      string                      `json:"user"`
			Agent     string                      `json:"agent"`
			Resources *apitypes.ResourceSelection `json:"resource_selection,omitempty"`
		}{prior.Content, reply.Content, apitypes.ResourceSelectionFromMetadata(prior.Metadata)})
		if len(turn)+1 > budget {
			continue
		}
		budget -= len(turn) + 1
		turns = append(turns, string(turn))
	}
	fallback := message.Content
	currentInput := "Current user message:\n" + message.Content
	if hadAttachments {
		currentInput = unavailableFiles + "\n\n" + currentInput
		fallback = currentInput
	}
	if len(turns) == 0 {
		return fallback
	}
	slices.Reverse(turns)
	input := "The remote session context was lost. Use the following completed turns as background. Historical resource selections describe those turns only; do not apply them to the current turn unless selected again. Do not repeat prior actions. Respond to the current user message.\n[" +
		strings.Join(turns, ",") + "]\n\n" + currentInput
	// Leave room for the Relay request envelope when the current message
	// alone is already close to the request size limit.
	if encoded, _ := json.Marshal(input); len(encoded) > (1<<20)-1024 {
		return fallback
	}
	return input
}

func cloudTaskCanRestoreContext(result relay.Response, remote *relay.HTTPError, knownUnsubmitted bool) bool {
	if result.Status == "failed" && result.Error != nil && result.Error.Code == "relay_branch_unsupported" {
		return true
	}
	// The same 404 can follow the loss of an earlier submission record.
	// Only allow recovery while every earlier attempt was ruled out.
	return knownUnsubmitted && remote != nil && remote.Status == http.StatusNotFound &&
		remote.Detail.Code == "response_not_found" && remote.Detail.ResponseID == ""
}

func cloudTaskRejectedBeforeExecution(result relay.Response) bool {
	if result.Status != "failed" || result.Error == nil || result.ID == "" {
		return false
	}
	switch result.Error.Code {
	case "admission_failed", "agent_busy", "agent_offline", "agent_unavailable":
		return true
	default:
		return false
	}
}

// Poll known requests by ID and reuse the current key until Relay confirms
// that the attempt did not execute.
func (h *Handler) awaitCloudTask(ctx context.Context, room im.Room, message im.Message, previous string) (relay.Response, error) {
	if room.CloudAgent.Provider == "scion" {
		return h.awaitScionChat(ctx, room, message)
	}
	anchorResponseID := cloudTaskTranscriptAnchor(room, message.ID)
	metadata := maps.Clone(message.Metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}
	responseID, _ := metadata[cloudTaskResponseKey].(string)
	_, recovering := metadata[cloudTaskRecoveryKey].(string)
	startedAtKey, retryAfterKey := cloudTaskStartedAtKey, cloudTaskRetryAfterKey
	if recovering {
		startedAtKey, retryAfterKey = cloudTaskRecoveryStartKey, cloudTaskRecoveryRetryKey
	}
	startedAt, _ := metadata[startedAtKey].(string)
	unsubmitted, _ := metadata[cloudTaskUnsubmittedKey].(bool)
	submissionStartedAt, err := time.Parse(time.RFC3339Nano, startedAt)
	if err != nil {
		submissionStartedAt = message.CreatedAt
		if unsubmitted && !recovering && responseID == "" {
			submissionStartedAt = time.Now().UTC()
		}
	}
	// Reconfirm the checkpoint before the first POST after a worker restart.
	needsCheckpoint := true
	checkpoint := func() error {
		needsCheckpoint = false
		return retryCloudTaskWrite(ctx, func() error {
			_, err := h.im.UpdateDeliveredMessageMetadata(room.ID, message.ID, message.SenderID, metadata)
			return err
		})
	}
	var relayFiles []relay.File
	if saved, ok := metadata[cloudTaskInputFilesKey]; ok {
		data, err := json.Marshal(saved)
		if err != nil || json.Unmarshal(data, &relayFiles) != nil || len(relayFiles) != len(message.Attachments) {
			return relay.Response{}, errCloudTaskResultUnavailable
		}
	}
	invalidPolls := 0
	for {
		if ctx.Err() != nil {
			return relay.Response{}, ctx.Err()
		}
		responseID, _ := metadata[cloudTaskResponseKey].(string)
		retryAfter, _ := metadata[retryAfterKey].(string)
		recoveryInput, recovering := metadata[cloudTaskRecoveryKey].(string)
		unsubmitted, _ := metadata[cloudTaskUnsubmittedKey].(bool)
		knownUnsubmitted := unsubmitted && !recovering && responseID == ""
		freshSubmission := knownUnsubmitted && retryAfter == ""
		submissionDeadline := submissionStartedAt.Add(10 * time.Minute)
		if responseID == "" && len(message.Attachments) > 0 && relayFiles == nil &&
			(freshSubmission || time.Now().Before(submissionDeadline)) {
			uploadDeadline := submissionDeadline
			if freshSubmission {
				uploadDeadline = time.Now().Add(10 * time.Minute)
			}
			uploadCtx, cancel := context.WithDeadline(ctx, uploadDeadline)
			files, err := h.uploadCloudTaskAttachments(uploadCtx, room, message)
			cancel()
			if err != nil {
				return relay.Response{}, err
			}
			relayFiles = files
			metadata[cloudTaskInputFilesKey] = files
			needsCheckpoint = true
			if freshSubmission {
				submissionStartedAt = time.Now().UTC()
				submissionDeadline = submissionStartedAt.Add(10 * time.Minute)
			}
		}
		if knownUnsubmitted {
			// Consume this marker before the POST so a restart cannot mistake
			// an already attempted submission for a new one.
			delete(metadata, cloudTaskUnsubmittedKey)
			metadata[startedAtKey] = submissionStartedAt.Format(time.RFC3339Nano)
			needsCheckpoint = true
		}
		if responseID == "" && needsCheckpoint && time.Now().Before(submissionDeadline) && checkpoint() != nil {
			return relay.Response{}, errCloudTaskPersistence
		}
		if responseID == "" && !time.Now().Before(submissionDeadline) {
			if !unsubmitted {
				return relay.Response{}, errCloudTaskResultUnavailable
			}
			return relay.Response{}, fmt.Errorf("request recovery window expired")
		}
		callDeadline := time.Now().Add(30 * time.Second)
		if responseID == "" && submissionDeadline.Before(callDeadline) {
			callDeadline = submissionDeadline
		}
		callCtx, cancel := context.WithDeadline(ctx, callDeadline)
		var result relay.Response
		var err error
		var remote *relay.HTTPError
		if responseID != "" {
			result, err = h.relayManager.ChatResponse(callCtx, room.CloudAgent.AgentID, room.CloudAgent.ConnectionID, responseID)
		} else {
			key, input, parent := "task:"+room.ID+":"+message.ID, message.Content, previous
			if recovering {
				key, input, parent = "task-recovery:"+room.ID+":"+message.ID, recoveryInput, ""
			}
			if retryAfter != "" {
				key = fmt.Sprintf("task-recovery:%x", sha256.Sum256([]byte(key+"\x00"+retryAfter)))
			}
			var refs []apitypes.ResourceReference
			if selection := apitypes.ResourceSelectionFromMetadata(message.Metadata); selection != nil {
				for _, ref := range selection.Refs {
					refs = append(refs, ref.ResourceReference)
				}
			}
			result, err = h.relayManager.ChatWithTaskResources(callCtx, room.CloudAgent.AgentID, room.CloudAgent.ConnectionID, key, input, parent, room.ID, anchorResponseID, refs, relayFiles...)
			if !errors.Is(err, relay.ErrNotSubmitted) && errors.As(err, &remote) {
				if id := remote.PendingResponseID(); id != "" {
					result.ID, result.Status, err = id, "in_progress", nil
					remote = nil
				}
			}
		}
		cancel()
		if errors.Is(err, relay.ErrInvalidChatResponse) {
			invalidPolls++
			if invalidPolls >= cloudTaskMaxInvalidPolls {
				return relay.Response{}, errCloudTaskResultUnavailable
			}
		} else if err == nil {
			invalidPolls = 0
		}
		restore := !recovering && previous != "" && cloudTaskCanRestoreContext(result, remote, knownUnsubmitted)
		retryRejected := err == nil && result.ID != retryAfter && cloudTaskRejectedBeforeExecution(result)
		metadataChanged := true
		switch {
		case restore:
			startedAtKey, retryAfterKey = cloudTaskRecoveryStartKey, cloudTaskRecoveryRetryKey
			submissionStartedAt = time.Now().UTC()
			metadata[cloudTaskRecoveryKey] = cloudTaskRecoveryInput(room, message)
			metadata[startedAtKey] = submissionStartedAt.Format(time.RFC3339Nano)
			delete(metadata, cloudTaskResponseKey)
			delete(metadata, retryAfterKey)
		case retryRejected:
			// Relay and the executor reject these requests before execution.
			// A recorded rejection is terminal for its key, so persist the
			// identity of the next attempt before sending it.
			metadata[retryAfterKey] = result.ID
			if !recovering {
				metadata[cloudTaskUnsubmittedKey] = true
				metadata[startedAtKey] = submissionStartedAt.Format(time.RFC3339Nano)
			}
			delete(metadata, cloudTaskResponseKey)
		case result.ID != "" && result.ID != responseID:
			delete(metadata, cloudTaskUnsubmittedKey)
			metadata[cloudTaskResponseKey] = result.ID
		case knownUnsubmitted && errors.Is(err, relay.ErrNotSubmitted):
			// This attempt never reached POST. Preserve the proof that there
			// was no prior submission eligible for an ambiguous replay.
			metadata[cloudTaskUnsubmittedKey] = true
		case knownUnsubmitted && remote != nil && remote.Detail.ResponseID == "" &&
			((remote.Status == http.StatusServiceUnavailable && (remote.Detail.Code == "agent_offline" || remote.Detail.Code == "agent_unhealthy")) ||
				(remote.Status == http.StatusConflict && remote.Detail.Code == "agent_busy")):
			// Relay rejected the POST before assigning a response ID. Restore
			// eligibility only if no earlier attempt had an unknown outcome.
			metadata[cloudTaskUnsubmittedKey] = true
		default:
			metadataChanged = false
		}
		if metadataChanged && checkpoint() != nil {
			return result, errCloudTaskPersistence
		}
		if restore {
			continue
		}
		if err == nil && !retryRejected && result.Status != "in_progress" && result.Status != "queued" {
			return result, nil
		}
		if err != nil && !cloudTaskRetryable(err) {
			// A later rejection cannot establish the outcome of an earlier
			// submission. The local size limit rejects the same body before
			// any POST, so keep the specific size error.
			if !knownUnsubmitted && !errors.Is(err, relay.ErrRequestTooLarge) {
				return result, errCloudTaskResultUnavailable
			}
			return result, err
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func cloudTaskRetryable(err error) bool {
	if errors.Is(err, relay.ErrChatReference) || errors.Is(err, relay.ErrRequestTooLarge) {
		return false
	}
	var remote *relay.HTTPError
	if errors.As(err, &remote) {
		if remote.Status == http.StatusConflict && remote.Detail.Code == "agent_busy" {
			return true
		}
		return remote.Status >= http.StatusInternalServerError || remote.Status == http.StatusRequestTimeout || remote.Status == http.StatusTooManyRequests
	}
	return true
}

func (h *Handler) uploadCloudTaskAttachments(ctx context.Context, room im.Room, message im.Message) ([]relay.File, error) {
	var relayFiles []relay.File
	for _, attachment := range message.Attachments {
		source, err := h.im.RoomAttachmentFile(room.ID, attachment.ID)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errCloudTaskAttachment, err)
		}
		file, err := h.relayManager.UploadAttachment(ctx, room.CloudAgent.AgentID, room.CloudAgent.ConnectionID, message.ID, attachment, func() (io.ReadCloser, error) {
			return os.Open(source.Path)
		})
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errCloudTaskAttachment, err)
		}
		relayFiles = append(relayFiles, file)
	}
	return relayFiles, nil
}

func (h *Handler) cloudOutputAttachments(ctx context.Context, room im.Room, files []relay.File) ([]im.MessageAttachmentUpload, func(), error) {
	paths := make([]string, len(files))
	uploads := make([]im.MessageAttachmentUpload, len(files))
	for i, file := range files {
		uploads[i] = im.MessageAttachmentUpload{Name: file.Name, MediaType: file.MediaType, SizeBytes: file.Size, Open: func() (io.ReadCloser, error) {
			return os.Open(paths[i])
		}}
	}
	cleanup := func() {
		for _, path := range paths {
			if path != "" {
				_ = os.Remove(path)
			}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var delivered []im.MessageAttachmentUpload
	var transferErr error
	var totalBytes int64
	for i, file := range files {
		if err := im.ValidateMessageAttachmentUploads(uploads[i : i+1]); err != nil {
			transferErr = err
			continue
		}
		if len(delivered) >= im.MaxAttachmentsPerMessage || file.Size > im.MaxAttachmentMessageBytes-totalBytes {
			transferErr = fmt.Errorf("output attachments exceed conversation limits")
			continue
		}
		path, err := h.stageCloudOutputAttachment(ctx, room, file)
		paths[i] = path
		if err != nil {
			transferErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		delivered = append(delivered, uploads[i])
		totalBytes += file.Size
	}
	return delivered, cleanup, transferErr
}

func (h *Handler) stageCloudOutputAttachment(ctx context.Context, room im.Room, file relay.File) (string, error) {
	target, err := os.CreateTemp("", "csgclaw-relay-output-*")
	if err != nil {
		return "", err
	}
	for attempt := 0; attempt < 3; attempt++ {
		if err = target.Truncate(0); err != nil {
			break
		}
		if _, err = target.Seek(0, io.SeekStart); err != nil {
			break
		}
		err = h.relayManager.DownloadAttachment(ctx, room.CloudAgent.AgentID, room.CloudAgent.ConnectionID, file, target)
		var remote *relay.HTTPError
		if err == nil || ctx.Err() != nil || (errors.As(err, &remote) && remote.Status >= 400 && remote.Status < 500) {
			break
		}
	}
	return target.Name(), errors.Join(err, target.Close())
}
