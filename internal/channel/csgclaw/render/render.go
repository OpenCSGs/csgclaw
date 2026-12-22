package render

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"csgclaw/internal/activity"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/identity"
)

const (
	AgentActivityVersion  = 1
	AgentActivityType     = "com.opencsg.csgclaw.agent.activity"
	AgentToolMsgType      = "com.opencsg.csgclaw.agent.tool"
	AgentActionMsgType    = "com.opencsg.csgclaw.agent.action"
	AgentQuestionMsgType  = "com.opencsg.csgclaw.agent.question"
	CSGClawMetadataKey    = "csgclaw"
	AgentActivityMetaKey  = "agent_activity"
	RuntimeErrorMetaKey   = "runtime_error"
	RuntimeErrorDetailKey = "error_detail"
)

type TurnRenderer struct {
	text                      strings.Builder
	toolSnapshots             map[string]activityTool
	toolSignatures            map[string]string
	promptError               string
	promptErrorCode           string
	exitCode                  *int
	runtimeExit               *diagnostics.ProcessExit
	limit                     int64
	locale                    string
	userInput                 *activity.RequestUserInputArgs
	userInputFallback         string
	userInputFallbackExplicit bool
	resourceLinks             []activity.ResourceLink
	resourceURIs              map[string]struct{}
}

func NewTurnRenderer() *TurnRenderer {
	return &TurnRenderer{
		toolSnapshots:  make(map[string]activityTool),
		toolSignatures: make(map[string]string),
		resourceURIs:   make(map[string]struct{}),
	}
}

func (r *TurnRenderer) ApplyText(event activity.RuntimeEvent) {
	if r == nil {
		return
	}

	switch event.Kind {
	case activity.RuntimeEventTextDelta:
		if event.Text != "" {
			_, _ = r.text.WriteString(event.Text)
		}
	case activity.RuntimeEventPromptFailed:
		r.SetPromptError(event.Error)
	}
}

func (r *TurnRenderer) FinalMessages() []string {
	if r == nil {
		return nil
	}
	var messages []string
	if r.userInputFallbackExplicit && strings.TrimSpace(r.userInputFallback) != "" {
		messages = append(messages, appendResourceLinks(strings.TrimSpace(r.userInputFallback), r.resourceLinks))
	} else if text := strings.TrimSpace(r.text.String()); text != "" {
		messages = append(messages, appendResourceLinks(text, r.resourceLinks))
	} else if fallback := strings.TrimSpace(r.userInputFallback); fallback != "" {
		messages = append(messages, appendResourceLinks(fallback, r.resourceLinks))
	} else if links := resourceLinksMarkdown(r.resourceLinks); links != "" {
		messages = append(messages, links)
	}
	if r.promptError != "" {
		messages = append(messages, r.publicPromptError().Message)
	}
	return messages
}

func (r *TurnRenderer) ApplyStructuredOutput(event activity.RuntimeEvent) {
	if r == nil || event.Kind != activity.RuntimeEventStructuredOutput {
		return
	}
	artifact, ok := event.Payload.(activity.StructuredOutputArtifact)
	if !ok {
		return
	}
	if r.userInput == nil && artifact.RequestUserInput != nil {
		copy := *artifact.RequestUserInput
		copy.Questions = append([]activity.RequestUserInputQuestion(nil), artifact.RequestUserInput.Questions...)
		for index := range copy.Questions {
			copy.Questions[index].Options = append([]activity.RequestUserInputOption(nil), artifact.RequestUserInput.Questions[index].Options...)
		}
		r.userInput = &copy
		r.userInputFallback = strings.TrimSpace(event.Text)
		r.userInputFallbackExplicit = r.userInputFallback != ""
		if r.userInputFallback == "" {
			r.userInputFallback = "Please answer the questions below."
		}
	}
	for _, link := range artifact.ResourceLinks {
		if len(r.resourceLinks) >= 16 {
			break
		}
		if _, exists := r.resourceURIs[link.URI]; exists {
			continue
		}
		r.resourceURIs[link.URI] = struct{}{}
		r.resourceLinks = append(r.resourceLinks, link)
	}
}

func (r *TurnRenderer) RequestUserInput() *activity.RequestUserInputArgs {
	if r == nil || r.userInput == nil {
		return nil
	}
	copy := *r.userInput
	copy.Questions = append([]activity.RequestUserInputQuestion(nil), r.userInput.Questions...)
	for index := range copy.Questions {
		copy.Questions[index].Options = append([]activity.RequestUserInputOption(nil), r.userInput.Questions[index].Options...)
	}
	return &copy
}

func (r *TurnRenderer) DiscardStructuredOutput() {
	if r == nil {
		return
	}
	r.userInput = nil
	r.userInputFallback = ""
	r.userInputFallbackExplicit = false
	r.resourceLinks = nil
	clear(r.resourceURIs)
}

func appendResourceLinks(text string, links []activity.ResourceLink) string {
	markdown := resourceLinksMarkdown(links)
	if markdown == "" {
		return text
	}
	return strings.TrimSpace(text) + "\n\n" + markdown
}

func resourceLinksMarkdown(links []activity.ResourceLink) string {
	if len(links) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Links\n")
	for _, link := range links {
		label := strings.TrimSpace(link.Title)
		if label == "" {
			label = strings.TrimSpace(link.Name)
		}
		label = strings.NewReplacer("[", "\\[", "]", "\\]").Replace(label)
		b.WriteString("- ")
		if iconURI := resourceLinkIconURI(link); iconURI != "" {
			b.WriteString(`<img class="resource-link-icon" src="`)
			b.WriteString(html.EscapeString(iconURI))
			b.WriteString(`" alt="" aria-hidden="true"> `)
		}
		b.WriteString("[")
		b.WriteString(label)
		b.WriteString("](<")
		b.WriteString(link.URI)
		b.WriteString(">)")
		if description := strings.TrimSpace(link.Description); description != "" {
			b.WriteString(" - ")
			b.WriteString(strings.ReplaceAll(description, "\n", " "))
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func resourceLinkIconURI(link activity.ResourceLink) string {
	for _, icon := range link.Icons {
		raw, ok := icon["src"].(string)
		if !ok {
			continue
		}
		iconURI := strings.TrimSpace(raw)
		parsed, err := url.Parse(iconURI)
		if err != nil || parsed.Host == "" {
			continue
		}
		if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
			continue
		}
		return iconURI
	}
	return ""
}

func (r *TurnRenderer) SetPromptError(err string) {
	r.SetPromptErrorWithCode("", err)
}

// SetPromptErrorWithCode preserves stable runtime codes that cannot reliably be
// inferred from provider-specific diagnostic text.
func (r *TurnRenderer) SetPromptErrorWithCode(code, err string) {
	if r != nil {
		r.promptError = strings.TrimSpace(err)
		r.promptErrorCode = strings.TrimSpace(code)
		r.exitCode, r.limit, r.runtimeExit = nil, 0, nil
	}
}

// Never interpolate raw stderr or a provider's error message into public output.
func (r *TurnRenderer) SetFailureDetails(exitCode *int, limit int64, exit *diagnostics.ProcessExit) {
	r.exitCode, r.limit, r.runtimeExit = exitCode, limit, exit
}

func (r *TurnRenderer) SetLocale(locale string) {
	if r != nil {
		r.locale = strings.TrimSpace(locale)
	}
}

type PublicPromptError struct {
	Code    string
	Message string
}

var promptErrorHTTPStatusPattern = regexp.MustCompile(`(?i)\b(?:unexpected\s+status|http(?:/\d(?:\.\d)?)?(?:\s+status)?|status\s+code)[:=]?\s+(\d{3})\b`)

func (r *TurnRenderer) PromptError() PublicPromptError {
	if r == nil || r.promptError == "" {
		return PublicPromptError{}
	}
	return r.publicPromptError()
}

func (r *TurnRenderer) publicPromptError() PublicPromptError {
	code := "internal_error"
	if status, ok := promptErrorHTTPStatus(r.promptError); ok {
		switch {
		case status == 400 || status == 422:
			code = "invalid_request"
		case status == 401:
			code = "authentication_error"
		case status == 402:
			code = "insufficient_balance"
		case status == 403:
			code = "forbidden"
		case status == 404:
			code = "not_found"
		case status == 413:
			code = "request_too_large"
		case status == 429:
			code = "rate_limit_exceeded"
		case status >= 500 && status <= 599:
			code = "upstream_unavailable"
		}
	}
	// Structured turn failures take precedence over incidental HTTP statuses.
	switch r.promptErrorCode {
	case "rate_limit_exceeded", "task_budget_exceeded", "runtime_exited", "runtime_interrupted", "tool_limit_exceeded", "turn_timeout", "turn_usage_limit",
		"request_too_large", "context_length_exceeded", "context_compaction_failed", "empty_agent_response", "output_token_limit",
		"capacity_exceeded", "queue_full", "user_g_rate_limit_exceeded", "user_rate_limit_exceeded", "token_plan_quota_exceeded",
		"invalid_resource_reference", "resource_not_attached", "resource_disabled", "resource_unavailable", "resource_service_unavailable":
		code = r.promptErrorCode
	}
	zh := strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.locale)), "zh") || strings.TrimSpace(r.locale) == ""
	messages := map[string][2]string{
		"task_budget_exceeded":         {"父任务的累计执行预算已用完。请核对已保存的进度，将剩余工作拆成新任务。", "This task has reached its cumulative budget. Review saved progress and start a new task for the remaining work."},
		"runtime_exited":               {"智能体进程在执行中退出。请检查活动记录和已完成的操作，再决定是否重试。", "The agent process exited during this turn. Check activity and completed actions before retrying."},
		"runtime_interrupted":          {"智能体运行时中断了本轮执行。请在活动记录中查看已完成的步骤。", "The agent runtime interrupted this turn. Check activity for completed steps."},
		"tool_limit_exceeded":          {"本轮工具调用已达上限，执行已停止。请查看已完成的步骤，缩小任务范围后继续。", "This turn reached its tool call limit. Check completed steps and continue with a smaller task."},
		"turn_timeout":                 {"本轮执行已超时。请查看已完成的步骤，再决定是否继续。", "This turn timed out. Check completed steps before continuing."},
		"turn_usage_limit":             {"本轮已达到 token 用量上限，执行已停止。请查看已完成的步骤后继续。", "This turn reached its token limit. Check completed steps before continuing."},
		"invalid_resource_reference":   {"资源选择无效，请重新选择后发送。", "The resource selection is invalid. Select resources again."},
		"resource_not_attached":        {"所选资源已经移除，请检查 Agent 资源。", "A selected resource was removed. Check the Agent resources."},
		"resource_disabled":            {"所选资源已经停用，请检查 Agent 资源。", "A selected resource is disabled. Check the Agent resources."},
		"resource_service_unavailable": {"资源服务暂时不可用，请稍后重试。", "The resource service is unavailable. Try again later."},
		"resource_unavailable":         {"所选资源暂时不可用，请检查连接或授权。", "A selected resource is unavailable. Check its connection or authorization."},
		"context_length_exceeded":      {"本次内容超过模型容量，请拆分输入、检查模型容量设置或选择容量更大的模型。已有对话已保留。", "This request exceeds the model context capacity. Split the input, check the context settings, or choose a model with a larger context window. Your conversation has been preserved."},
		"context_compaction_failed":    {"暂时无法整理对话，已有记录已保留。请重试或选择容量更大的模型。", "The conversation could not be compacted. Your history has been preserved. Retry or choose a model with a larger context window."},
		"empty_agent_response":         {"智能体没有返回回答。请重试或换一个模型。", "The agent did not return an answer. Try again or choose another model."},
		"output_token_limit":           {"模型达到输出上限，回答未完成。请拆分任务或降低推理强度后重试。", "The model reached its output limit before completing the answer. Split the task or lower the reasoning effort and try again."},
		"request_too_large":            {"本轮模型请求体过大。请拆分任务、减少图片或附件，或新建会话。", "The model request is too large. Split the task, reduce the number or size of images and attachments, or start a new conversation."},
		"invalid_request":              {"请求内容无效，请检查后重试。", "The request is invalid. Check it and try again."},
		"authentication_error":         {"模型服务认证失败，请联系管理员检查配置。", "Model service authentication failed. Contact an administrator."},
		"insufficient_balance":         {"模型服务余额不足，请充值或联系管理员后重试。", "The model service balance is insufficient. Add funds or contact an administrator."},
		"forbidden":                    {"当前账号无权访问模型服务，请联系管理员。", "The account cannot access the model service. Contact an administrator."},
		"not_found":                    {"请求的模型服务不存在，请联系管理员检查配置。", "The requested model service was not found. Contact an administrator."},
		"rate_limit_exceeded":          {"请求过于频繁，请稍后重试。", "Too many requests. Try again later."},
		"capacity_exceeded":            {"当前模型容量已满，请稍后重试或切换其他模型。", "Model capacity is currently full. Try again later or choose another model."},
		"queue_full":                   {"当前模型请求队列已满，请稍后重试或切换其他模型。", "The model request queue is currently full. Try again later or choose another model."},
		"user_g_rate_limit_exceeded":   {"当前账号全局请求速率超限，请稍后重试。", "Your account's global request rate limit has been reached. Try again later."},
		"user_rate_limit_exceeded":     {"当前模型请求速率超限，请稍后重试。", "Your request rate limit for this model has been reached. Try again later."},
		"token_plan_quota_exceeded":    {"当前模型的 Token Plan 额度已用尽，请切换其他模型或等待额度重置。", "The Token Plan quota for this model has been exhausted. Switch to another model or wait for the quota to reset."},
		"upstream_unavailable":         {"模型服务暂时不可用，请稍后重试。", "The model service is temporarily unavailable. Try again later."},
		"internal_error":               {"消息处理失败，请稍后重试或前往「活动记录」查看具体原因。", "An error occurred while processing the message. Try again later."},
	}
	pair := messages[code]
	if code == "runtime_exited" && r.runtimeExit != nil {
		pair = processExitMessage(r.runtimeExit)
	} else if code == "runtime_exited" && r.exitCode != nil {
		pair[0] = fmt.Sprintf("智能体进程在执行中退出（退出码 %d）。请检查已完成的操作，再决定是否重试。", *r.exitCode)
		pair[1] = fmt.Sprintf("The agent exited during this turn (exit code %d). Check completed actions before retrying.", *r.exitCode)
	}
	if r.limit > 0 {
		switch code {
		case "tool_limit_exceeded":
			pair[0] = fmt.Sprintf("本轮工具调用已达上限（%d 次）。请查看已完成的步骤，缩小任务范围后继续。", r.limit)
			pair[1] = fmt.Sprintf("Tool limit reached (%d calls). Check completed steps and continue with a smaller task.", r.limit)
		case "turn_usage_limit":
			pair[0] = fmt.Sprintf("本轮已达到 %d token 上限（含缓存输入）。请查看已完成的步骤后继续。", r.limit)
			pair[1] = fmt.Sprintf("This turn reached its limit of %d tokens including cached input. Check completed steps before continuing.", r.limit)
		case "turn_timeout":
			pair[0] = fmt.Sprintf("本轮执行已超时（上限 %d 秒）。请检查已完成的操作，再决定是否继续。", r.limit)
			pair[1] = fmt.Sprintf("This turn reached its %d-second time limit. Check completed steps before continuing.", r.limit)
		}
	}
	message := pair[1]
	if zh {
		message = pair[0]
	}
	if billingURL := promptErrorBillingURL(r.promptError); code == "insufficient_balance" && billingURL != "" {
		label := "Recharge account"
		if zh {
			label = "前往充值"
		}
		message += fmt.Sprintf("\n\n👉 [%s](%s)", label, billingURL)
	}
	return PublicPromptError{Code: code, Message: message}
}

func promptErrorHTTPStatus(raw string) (int, bool) {
	match := promptErrorHTTPStatusPattern.FindStringSubmatch(raw)
	if len(match) != 2 {
		return 0, false
	}
	status, err := strconv.Atoi(match[1])
	return status, err == nil
}

func promptErrorBillingURL(raw string) string {
	marker := "[Recharge your account]("
	start := strings.Index(raw, marker)
	if start < 0 {
		return ""
	}
	value := strings.TrimSpace(raw[start+len(marker):])
	if end := strings.IndexByte(value, ')'); end >= 0 {
		value = value[:end]
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	return parsed.String()
}

// IsPromptErrorMessage reports whether text is the error message generated by
// this renderer, rather than ordinary model-authored output with similar text.
func (r *TurnRenderer) IsPromptErrorMessage(text string) bool {
	return r != nil && r.promptError != "" && strings.TrimSpace(text) == strings.TrimSpace(r.publicPromptError().Message)
}

func (r *TurnRenderer) RenderActivity(event activity.RuntimeEvent, channel, roomID, senderID string) (RenderedActivity, bool) {
	if r == nil {
		return RenderedActivity{}, false
	}
	switch event.Kind {
	case activity.RuntimeEventToolCallStart:
		tool, changed := r.mergeToolSnapshot(event)
		if !changed {
			return RenderedActivity{}, false
		}
		return renderActivityPayload(event, channel, roomID, senderID, toolActivityContent(event, tool))
	case activity.RuntimeEventToolCallUpdate:
		tool, changed := r.mergeToolSnapshot(event)
		if !changed {
			return RenderedActivity{}, false
		}
		return renderActivityPayload(event, channel, roomID, senderID, toolActivityContent(event, tool))
	case activity.RuntimeEventActionRequest, activity.RuntimeEventActionDecision:
		snapshot, ok := event.Payload.(activity.ActivitySnapshot)
		if !ok {
			return RenderedActivity{}, false
		}
		if event.ActionID == "" {
			event.ActionID = snapshot.ID
		}
		return renderActivityPayload(event, channel, roomID, senderID, actionActivityContent(event, snapshot))
	case activity.RuntimeEventUserInputRequest, activity.RuntimeEventUserInputResolved:
		snapshot, ok := event.Payload.(activity.UserInputSnapshot)
		if !ok {
			return RenderedActivity{}, false
		}
		if event.UserInputID == "" {
			event.UserInputID = snapshot.ID
		}
		return renderQuestionActivity(event, channel, roomID, senderID, snapshot)
	default:
		return RenderedActivity{}, false
	}
}

func (r *TurnRenderer) mergeToolSnapshot(event activity.RuntimeEvent) (activityTool, bool) {
	toolID := strings.TrimSpace(event.ToolCallID)
	if toolID == "" {
		return activityTool{}, false
	}

	tool := r.toolSnapshots[toolID]
	tool.ID = publicToolActivityID(event)
	mergeString(&tool.Kind, event.ToolKind)
	mergeString(&tool.Title, event.ToolTitle)
	mergeString(&tool.InputSummary, event.ToolInputSummary)
	mergeString(&tool.OutputSummary, event.ToolOutputSummary)
	if strings.TrimSpace(event.ToolStatus) != "" {
		tool.Status = normalizedToolStatus(event.ToolStatus)
	}
	if tool.Title == "" {
		tool.Title = "Run tool"
	}
	if tool.Status == "" {
		tool.Status = "running"
	}

	signature := toolSignature(tool)
	if r.toolSignatures[toolID] == signature {
		return tool, false
	}
	r.toolSnapshots[toolID] = tool
	r.toolSignatures[toolID] = signature
	return tool, true
}

func displayToolTitle(event activity.RuntimeEvent) string {
	title := strings.TrimSpace(event.ToolTitle)
	if title == "" {
		title = "Run tool"
	}
	return title
}

func normalizedToolStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "in_progress":
		return "running"
	default:
		return strings.ToLower(strings.TrimSpace(status))
	}
}

type RenderedActivity struct {
	MessageID string
	Text      string
	Metadata  map[string]any
}

func renderActivityPayload(event activity.RuntimeEvent, channel, roomID, senderID string, content any) (RenderedActivity, bool) {
	payload := newAgentActivityPayload(event, channel, roomID, senderID, content)
	data, err := json.Marshal(payload)
	if err != nil {
		return RenderedActivity{}, false
	}
	return RenderedActivity{MessageID: payload.EventID, Text: string(data)}, true
}

func renderQuestionActivity(event activity.RuntimeEvent, channel, roomID, senderID string, snapshot activity.UserInputSnapshot) (RenderedActivity, bool) {
	payload := newAgentActivityPayload(event, channel, roomID, senderID, questionActivityContent(snapshot))
	text := activity.UserInputQuestionMarkdown(snapshot)
	if text == "" {
		return RenderedActivity{}, false
	}
	return RenderedActivity{
		MessageID: payload.EventID,
		Text:      text,
		Metadata: map[string]any{
			CSGClawMetadataKey: map[string]any{AgentActivityMetaKey: payload},
		},
	}, true
}

func newAgentActivityPayload(event activity.RuntimeEvent, channel, roomID, senderID string, content any) agentActivityPayload {
	originServerTS := time.Now().UTC().UnixMilli()
	if !event.ReceivedAt.IsZero() {
		originServerTS = event.ReceivedAt.UnixMilli()
	}
	return agentActivityPayload{
		Type:           AgentActivityType,
		Version:        AgentActivityVersion,
		Channel:        strings.TrimSpace(channel),
		EventID:        activityEventID(event),
		RoomID:         strings.TrimSpace(roomID),
		Sender:         strings.TrimSpace(senderID),
		OriginServerTS: originServerTS,
		Content:        content,
	}
}

type agentActivityPayload struct {
	Type           string `json:"type"`
	Version        int    `json:"version"`
	Channel        string `json:"channel,omitempty"`
	EventID        string `json:"event_id"`
	RoomID         string `json:"room_id"`
	Sender         string `json:"sender"`
	OriginServerTS int64  `json:"origin_server_ts"`
	Content        any    `json:"content"`
}

type toolActivity struct {
	MsgType string       `json:"msgtype"`
	Body    string       `json:"body"`
	Tool    activityTool `json:"tool"`
}

type activityTool struct {
	ID            string `json:"id"`
	Kind          string `json:"kind,omitempty"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	InputSummary  string `json:"input_summary,omitempty"`
	OutputSummary string `json:"output_summary,omitempty"`
}

type actionActivity struct {
	MsgType string         `json:"msgtype"`
	Body    string         `json:"body"`
	Action  activityAction `json:"action"`
}

type questionActivity struct {
	MsgType  string                     `json:"msgtype"`
	Body     string                     `json:"body"`
	Question activity.UserInputSnapshot `json:"question"`
}

type activityAction struct {
	ID          string                           `json:"id"`
	Kind        string                           `json:"kind"`
	Title       string                           `json:"title"`
	Status      string                           `json:"status"`
	RequestedAt string                           `json:"requested_at,omitempty"`
	ExpiresAt   string                           `json:"expires_at,omitempty"`
	Options     []activity.ActionOptionSnapshot  `json:"options,omitempty"`
	Decision    *activity.ActionDecisionSnapshot `json:"decision,omitempty"`
}

func toolActivityContent(event activity.RuntimeEvent, tool activityTool) toolActivity {
	if tool.Status == "" {
		tool.Status = "running"
	}
	if tool.Title == "" {
		tool.Title = displayToolTitle(event)
	}
	return toolActivity{
		MsgType: AgentToolMsgType,
		Body:    fmt.Sprintf("Tool %s: %s", tool.Status, tool.Title),
		Tool:    tool,
	}
}

func actionActivityContent(event activity.RuntimeEvent, snapshot activity.ActivitySnapshot) actionActivity {
	status := string(snapshot.Status)
	bodyStatus := "Permission required"
	switch snapshot.Status {
	case activity.ActionStatusAllowed:
		bodyStatus = "Permission allowed"
	case activity.ActionStatusRejected:
		bodyStatus = "Permission rejected"
	case activity.ActionStatusExpired:
		bodyStatus = "Permission expired"
	case activity.ActionStatusCanceled:
		bodyStatus = "Permission canceled"
	}
	return actionActivity{
		MsgType: AgentActionMsgType,
		Body:    fmt.Sprintf("%s: %s", bodyStatus, displayToolTitle(event)),
		Action: activityAction{
			ID:          strings.TrimSpace(snapshot.ID),
			Kind:        firstActivityText(snapshot.Kind, activity.ActionKindPermission),
			Title:       firstActivityText(snapshot.Title, displayToolTitle(event)),
			Status:      status,
			RequestedAt: formatActivityTime(snapshot.RequestedAt),
			ExpiresAt:   formatActivityTime(snapshot.ExpiresAt),
			Options:     snapshot.Options,
			Decision:    snapshot.Decision,
		},
	}
}

func questionActivityContent(snapshot activity.UserInputSnapshot) questionActivity {
	body := "Question pending"
	switch snapshot.Status {
	case activity.UserInputStatusAnswered:
		body = "Question answered"
	case activity.UserInputStatusSkipped:
		body = "Question skipped"
	case activity.UserInputStatusExpired:
		body = "Question expired"
	case activity.UserInputStatusCanceled:
		body = "Question canceled"
	case activity.UserInputStatusInterrupted:
		body = "Question interrupted"
	}
	return questionActivity{
		MsgType:  AgentQuestionMsgType,
		Body:     body,
		Question: snapshot,
	}
}

func mergeString(target *string, value string) {
	value = strings.TrimSpace(value)
	if value != "" {
		*target = value
	}
}

func toolSignature(tool activityTool) string {
	return strings.Join([]string{
		tool.ID,
		tool.Kind,
		tool.Title,
		tool.Status,
		tool.InputSummary,
		tool.OutputSummary,
	}, "\x00")
}

func activityEventID(event activity.RuntimeEvent) string {
	if event.UserInputID != "" {
		return joinActivityIDParts([]string{"question", strings.TrimSpace(event.UserInputID)})
	}
	if event.ActionID != "" {
		return joinActivityIDParts([]string{"act", strings.TrimSpace(event.ActionID)})
	}
	if event.ToolCallID != "" {
		return joinActivityIDParts([]string{"tool", publicToolActivityID(event)})
	}
	parts := []string{"evt", string(event.Kind)}
	if event.MessageID != "" {
		parts = append(parts, event.MessageID)
	}
	// Question, action and tool updates above have a stable source ID.
	// Anonymous events can share a message and a receive timestamp.
	parts = append(parts, identity.NewID(""))
	return joinActivityIDParts(parts)
}

// InterruptPendingQuestionActivity converts a persisted question that can no
// longer have a live app-server request into a terminal interrupted snapshot.
func InterruptPendingQuestionActivity(content string, metadata map[string]any, now time.Time) (string, map[string]any, bool) {
	value, ok := agentActivityMetadata(metadata)
	if !ok {
		var legacy any
		if json.Unmarshal([]byte(strings.TrimSpace(content)), &legacy) != nil {
			return content, metadata, false
		}
		value = legacy
	}
	data, err := json.Marshal(value)
	if err != nil {
		return content, metadata, false
	}
	var payload struct {
		Type           string           `json:"type"`
		Version        int              `json:"version"`
		Channel        string           `json:"channel,omitempty"`
		EventID        string           `json:"event_id"`
		RoomID         string           `json:"room_id"`
		Sender         string           `json:"sender"`
		OriginServerTS int64            `json:"origin_server_ts"`
		Content        questionActivity `json:"content"`
	}
	if json.Unmarshal(data, &payload) != nil || payload.Type != AgentActivityType || payload.Content.MsgType != AgentQuestionMsgType || payload.Content.Question.Status != activity.UserInputStatusPending {
		return content, metadata, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	payload.Content.Question.Status = activity.UserInputStatusInterrupted
	resolvedAt := now.UTC()
	payload.Content.Question.ResolvedAt = &resolvedAt
	payload.Content.Question.Answers = nil
	payload.Content = questionActivityContent(payload.Content.Question)
	updated := cloneMetadata(metadata)
	namespace := metadataNamespace(updated)
	namespace[AgentActivityMetaKey] = payload
	return activity.UserInputQuestionMarkdown(payload.Content.Question), updated, true
}

func agentActivityMetadata(metadata map[string]any) (any, bool) {
	if metadata == nil {
		return nil, false
	}
	namespace, ok := metadata[CSGClawMetadataKey].(map[string]any)
	if !ok {
		return nil, false
	}
	value, ok := namespace[AgentActivityMetaKey]
	return value, ok && value != nil
}

func cloneMetadata(metadata map[string]any) map[string]any {
	out := make(map[string]any, len(metadata)+1)
	for key, value := range metadata {
		out[key] = value
	}
	if namespace, ok := metadata[CSGClawMetadataKey].(map[string]any); ok {
		cloned := make(map[string]any, len(namespace)+1)
		for key, value := range namespace {
			cloned[key] = value
		}
		out[CSGClawMetadataKey] = cloned
	}
	return out
}

func metadataNamespace(metadata map[string]any) map[string]any {
	if namespace, ok := metadata[CSGClawMetadataKey].(map[string]any); ok {
		return namespace
	}
	namespace := make(map[string]any)
	metadata[CSGClawMetadataKey] = namespace
	return namespace
}

func joinActivityIDParts(parts []string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, "-")
}

func publicToolActivityID(event activity.RuntimeEvent) string {
	return opaqueActivityIDPart(event.RuntimeKind, event.RuntimeID, event.SessionID, event.ToolCallID)
}

func opaqueActivityIDPart(parts ...string) string {
	normalized := make([]string, 0, len(parts))
	for _, part := range parts {
		normalized = append(normalized, strings.TrimSpace(part))
	}
	sum := sha256.Sum256([]byte(strings.Join(normalized, "\x00")))
	return fmt.Sprintf("%x", sum[:12])
}

func formatActivityTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func firstActivityText(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (r *TurnRenderer) ReplaceText(text string) { r.text.Reset(); r.text.WriteString(text) }
