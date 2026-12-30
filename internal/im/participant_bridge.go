package im

import (
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/slashcommand"
	"csgclaw/internal/taskmeta"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

type ParticipantBridge struct {
	resourceInput       func(context.Context, string, string, *apitypes.ResourceSelection) (string, string, error)
	mu                  sync.Mutex
	roomContext         roomtask.TurnContextProvider
	resetRoomContext    func(string)
	workerTurnEnd       func(roomtask.WorkerTurnEnd) error
	scheduledTurnFailed func(string, string, string, string) error
	scheduledTurnBegin  func(string, string, string) (bool, error)
	scheduledTurnEnd    func(string, string, string, string, string) error
	subscribers         map[string]map[chan ParticipantEvent]struct{}
	pending             map[string][]ParticipantEvent
	inflight            map[string]map[string]ParticipantEvent
	seen                map[string]map[string]struct{}
	overflowed          []ParticipantEvent
}

func (b *ParticipantBridge) SetScheduledTurnHandlers(begin func(string, string, string) (bool, error), end func(string, string, string, string, string) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scheduledTurnBegin, b.scheduledTurnEnd = begin, end
}

func (b *ParticipantBridge) BeginScheduledTurn(roomID, sourceID, agentID string) (bool, error) {
	b.mu.Lock()
	handler := b.scheduledTurnBegin
	b.mu.Unlock()
	if handler == nil {
		if (strings.HasPrefix(sourceID, "agent-task-task-scheduled-run-") || strings.HasPrefix(sourceID, "continuation:")) && strings.HasSuffix(sourceID, "-created") {
			return false, fmt.Errorf("scheduled task lifecycle is not configured")
		}
		return true, nil
	}
	return handler(roomID, sourceID, agentID)
}

func (b *ParticipantBridge) EndScheduledTurn(roomID, sourceID, agentID, outcome, summary string) error {
	b.mu.Lock()
	handler := b.scheduledTurnEnd
	b.mu.Unlock()
	if handler == nil {
		if strings.HasPrefix(sourceID, "agent-task-task-scheduled-run-") && strings.HasSuffix(sourceID, "-created") {
			return fmt.Errorf("scheduled task lifecycle is not configured")
		}
		return nil
	}
	return handler(roomID, sourceID, agentID, outcome, summary)
}

func (b *ParticipantBridge) SetScheduledTurnFailedHandler(handler func(string, string, string, string) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.scheduledTurnFailed = handler
}

func (b *ParticipantBridge) ScheduledTurnFailed(roomID, sourceID, agentID, failure string) error {
	b.mu.Lock()
	handler := b.scheduledTurnFailed
	b.mu.Unlock()
	if handler != nil {
		return handler(roomID, sourceID, agentID, failure)
	}
	return nil
}

// SetRoomContextProvider installs a server-owned context reader. Read it when
// a queued turn starts, not when the triggering message is persisted.
func (b *ParticipantBridge) SetRoomContextProvider(provider roomtask.TurnContextProvider) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roomContext = provider
}

func (b *ParticipantBridge) RoomContext(request roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
	b.mu.Lock()
	provider := b.roomContext
	b.mu.Unlock()
	if provider == nil {
		return roomtask.PrivateTurnContext{}, nil
	}
	return provider(request)
}

// Manual compaction runs outside the normal turn event stream.
func (b *ParticipantBridge) SetRoomContextResetter(reset func(string)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resetRoomContext = reset
}

func (b *ParticipantBridge) ResetRoomContext(conversationID string) {
	b.mu.Lock()
	reset := b.resetRoomContext
	b.mu.Unlock()
	if reset != nil {
		reset(conversationID)
	}
}

func (b *ParticipantBridge) SetWorkerTurnEndHandler(handler func(roomtask.WorkerTurnEnd) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.workerTurnEnd = handler
}

func (b *ParticipantBridge) EndWorkerTurn(end roomtask.WorkerTurnEnd) error {
	b.mu.Lock()
	handler := b.workerTurnEnd
	b.mu.Unlock()
	if handler == nil {
		return nil
	}
	return handler(end)
}

const maxPendingParticipantEventsPerParticipant = 64

func (b *ParticipantBridge) SetResourceInputProvider(provider func(context.Context, string, string, *apitypes.ResourceSelection) (string, string, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resourceInput = provider
}

func (b *ParticipantBridge) ResourceInput(ctx context.Context, agentID, content string, selection *apitypes.ResourceSelection) (string, string, error) {
	b.mu.Lock()
	provider := b.resourceInput
	b.mu.Unlock()
	if provider == nil {
		if selection != nil {
			return "", "", fmt.Errorf("资源输入服务不可用")
		}
		return content, "", nil
	}
	return provider(ctx, agentID, content, selection)
}

type ParticipantEvent struct {
	DirectFiles       bool                        `json:"-"`
	OnStarted         func() error                `json:"-"`
	OnDropped         func()                      `json:"-"`
	OnOverflow        func()                      `json:"-"`
	NotificationOnly  bool                        `json:"notification_only,omitempty"`
	MemoryUserID      string                      `json:"-"`
	MemoryText        string                      `json:"-"`
	ResourceSelection *apitypes.ResourceSelection `json:"resource_selection,omitempty"`
	RoomManager       bool                        `json:"room_manager,omitempty"`
	TaskAttempt       int                         `json:"task_attempt,omitempty"`
	TaskID            string                      `json:"task_id,omitempty"`
	MessageID         string                      `json:"message_id"`
	RoomID            string                      `json:"room_id"`
	Locale            string                      `json:"locale,omitempty"`
	Channel           string                      `json:"channel,omitempty"`
	ChatID            string                      `json:"chat_id,omitempty"`
	ChatType          string                      `json:"chat_type"`
	Sender            ParticipantSender           `json:"sender"`
	SenderID          string                      `json:"sender_id,omitempty"`
	Text              string                      `json:"text"`
	Attachments       []MessageAttachment         `json:"attachments,omitempty"`
	Timestamp         string                      `json:"timestamp"`
	Mentions          []string                    `json:"mentions,omitempty"`
	Mentioned         bool                        `json:"mentioned,omitempty"`
	ThreadRootID      string                      `json:"thread_root_id,omitempty"`
	ThreadContext     *ParticipantThreadContext   `json:"thread_context,omitempty"`
	Context           ParticipantMessageContext   `json:"context,omitempty"`
}

type ParticipantSender struct {
	Role        string `json:"role,omitempty"`
	ID          string `json:"id"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Description string `json:"description,omitempty"`
}

type ParticipantMessageContext struct {
	Channel          string            `json:"channel,omitempty"`
	Account          string            `json:"account,omitempty"`
	ChatID           string            `json:"chat_id,omitempty"`
	ChatType         string            `json:"chat_type,omitempty"`
	TopicID          string            `json:"topic_id,omitempty"`
	SpaceID          string            `json:"space_id,omitempty"`
	SpaceType        string            `json:"space_type,omitempty"`
	SenderID         string            `json:"sender_id,omitempty"`
	MessageID        string            `json:"message_id,omitempty"`
	Mentioned        bool              `json:"mentioned,omitempty"`
	ReplyToMessageID string            `json:"reply_to_message_id,omitempty"`
	ReplyToSenderID  string            `json:"reply_to_sender_id,omitempty"`
	ReplyHandles     map[string]string `json:"reply_handles,omitempty"`
	Raw              map[string]string `json:"raw,omitempty"`
}

type ParticipantThreadContext struct {
	RootMessageID string               `json:"root_message_id"`
	Context       []Message            `json:"context,omitempty"`
	Summary       ThreadContextSummary `json:"summary"`
}

type ParticipantSendMessageRequest struct {
	RoomID       string                     `json:"room_id"`
	ChatID       string                     `json:"chat_id,omitempty"`
	Text         string                     `json:"text"`
	Content      string                     `json:"content,omitempty"`
	MessageID    string                     `json:"message_id,omitempty"`
	ThreadRootID string                     `json:"thread_root_id,omitempty"`
	TopicID      string                     `json:"topic_id,omitempty"`
	Metadata     map[string]any             `json:"metadata,omitempty"`
	Context      *ParticipantMessageContext `json:"context,omitempty"`
	Attachments  []MessageAttachmentUpload  `json:"attachments,omitempty"`
}

func (r ParticipantSendMessageRequest) ResolvedRoomID() string {
	if roomID := strings.TrimSpace(r.RoomID); roomID != "" {
		return roomID
	}
	if chatID := strings.TrimSpace(r.ChatID); chatID != "" {
		return chatID
	}
	if r.Context != nil {
		return strings.TrimSpace(r.Context.ChatID)
	}
	return ""
}

func (r ParticipantSendMessageRequest) ResolvedText() string {
	if text := strings.TrimSpace(r.Text); text != "" {
		return r.Text
	}
	if content := strings.TrimSpace(r.Content); content != "" {
		return r.Content
	}
	return ""
}

func (r ParticipantSendMessageRequest) ResolvedThreadRootID() string {
	if rootID := strings.TrimSpace(r.ThreadRootID); rootID != "" {
		return rootID
	}
	if topicID := strings.TrimSpace(r.TopicID); topicID != "" {
		return topicID
	}
	if r.Context != nil {
		return strings.TrimSpace(r.Context.TopicID)
	}
	return ""
}

func NewParticipantBridge(string) *ParticipantBridge {
	return &ParticipantBridge{
		subscribers: make(map[string]map[chan ParticipantEvent]struct{}),
		pending:     make(map[string][]ParticipantEvent),
		inflight:    make(map[string]map[string]ParticipantEvent),
		seen:        make(map[string]map[string]struct{}),
	}
}

func (b *ParticipantBridge) Subscribe(participantID string) (<-chan ParticipantEvent, func()) {
	participantID = canonicalIMParticipantID(participantID)
	ch := make(chan ParticipantEvent, 16)

	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		b.flushOverflowCallbacks()
	}()
	if b.subscribers[participantID] == nil {
		b.subscribers[participantID] = make(map[chan ParticipantEvent]struct{})
	}
	b.subscribers[participantID][ch] = struct{}{}
	pending := append([]ParticipantEvent(nil), b.pending[participantID]...)
	delete(b.pending, participantID)

	for _, evt := range pending {
		select {
		case ch <- evt:
			b.markInflightLocked(participantID, evt)
		default:
			b.addPendingLocked(participantID, evt)
		}
	}

	var cancelOnce sync.Once
	cancel := func() {
		cancelOnce.Do(func() {
			b.mu.Lock()
			if subs, ok := b.subscribers[participantID]; ok {
				delete(subs, ch)
				if len(subs) == 0 {
					delete(b.subscribers, participantID)
				}
			}
			b.mu.Unlock()
			close(ch)
		})
	}
	return ch, cancel
}

func (b *ParticipantBridge) SubscriberCount(participantID string) int {
	participantID = canonicalIMParticipantID(participantID)
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers[participantID])
}

// MessageDeliveryState observes the actual routing queues. Seen messages have
// already been consumed; pending or inflight messages are still being handed off.
func (b *ParticipantBridge) MessageDeliveryState(roomID, messageID string, participantIDs []string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	seen := false
	for _, id := range participantIDs {
		id = canonicalIMParticipantID(id)
		for _, event := range b.pending[id] {
			if event.RoomID == roomID && event.MessageID == messageID {
				return "waiting"
			}
		}
		if event, ok := b.inflight[id][messageID]; ok && event.RoomID == roomID {
			return "waiting"
		}
		if _, ok := b.seen[id][messageID]; ok {
			seen = true
		}
	}
	if seen {
		return "unavailable"
	}
	return "no_execution"
}

func (b *ParticipantBridge) PublishMessageEvent(room Room, sender User, message Message) []string {
	var missed []string
	for _, participantID := range room.Members {
		if !shouldNotifyParticipant(room, sender, message, participantID) {
			continue
		}
		if !b.EnqueueMessageEvent(room, sender, message, participantID) {
			missed = append(missed, participantID)
		}
	}
	return missed
}

func (b *ParticipantBridge) EnqueueMessageEvent(room Room, sender User, message Message, participantID string) bool {
	participantID = canonicalIMParticipantID(participantID)
	if !shouldNotifyParticipant(room, sender, message, participantID) {
		return true
	}
	return b.enqueue(participantID, messageEventForParticipant(room, sender, message, participantID))
}

func (b *ParticipantBridge) EnqueueMessageEventWithText(room Room, sender User, message Message, participantID string, text string) bool {
	participantID = canonicalIMParticipantID(participantID)
	if !shouldNotifyParticipant(room, sender, message, participantID) {
		return true
	}
	evt := messageEventForParticipant(room, sender, message, participantID)
	evt.Text = participantActionTextForEvent(message, participantID, text)
	if messageMentionsParticipant(message, participantID) {
		ensureParticipantMentioned(&evt, participantID)
	}
	return b.enqueue(participantID, evt)
}

// EnqueueMessageEventWithStart is used for an outbox message. The callback runs
// only when the binding worker actually starts this event, which is the moment
// the message may become visible in the room transcript.
func (b *ParticipantBridge) EnqueueMessageEventWithStart(room Room, sender User, message Message, participantID string, start func() error) bool {
	return b.EnqueueMessageEventWithLifecycle(room, sender, message, participantID, start, nil, nil)
}

// EnqueueMessageEventWithLifecycle also carries the lifecycle callbacks. The
// ingress calls dropped when the pending row can never become a turn (withdrawn,
// reset, or deleted message). Bridge overflow is different: it is backpressure,
// not invalidation, so it calls overflow and leaves the shared outbox row alone.
func (b *ParticipantBridge) EnqueueMessageEventWithLifecycle(room Room, sender User, message Message, participantID string, start func() error, dropped func(), overflow func()) bool {
	participantID = canonicalIMParticipantID(participantID)
	if !shouldNotifyParticipant(room, sender, message, participantID) {
		return true
	}
	evt := messageEventForParticipant(room, sender, message, participantID)
	evt.OnStarted = start
	evt.OnDropped = dropped
	evt.OnOverflow = overflow
	return b.enqueue(participantID, evt)
}

// WouldNotify reports whether this message would produce a participant event.
// The API uses it to avoid creating a pending outbox row for a human-only
// message that no agent is addressed by.
func (b *ParticipantBridge) WouldNotify(room Room, sender User, message Message, participantID string) bool {
	return shouldNotifyParticipant(room, sender, message, canonicalIMParticipantID(participantID))
}

// HasBacklogFor reports whether the bridge still holds an undelivered event for
// this participant in this conversation. The bridge buffers events after its
// subscriber channel fills, so this state is invisible to the ingress
// SnapshotQueue; the API must treat it as busy instead of letting a newer
// message overtake it.
//
// The room and thread are part of the question, not an optimisation:
// conversations run concurrently, so a buffered event in another room or thread
// must not park a message here — the worker will start that turn in its own
// conversation, and deferring would hide a message it is free to receive.
//
// Only undelivered events count. An inflight event has already been handed to a
// subscriber, so the run loop owns it; once it starts, the lease covers the turn
// and the active-work check takes over. Counting it here would park every later
// message in the room behind an event the worker already holds, and a subscriber
// that delays its acknowledgement would stall the conversation indefinitely.
func (b *ParticipantBridge) HasBacklogFor(participantID, roomID, threadRootID string) bool {
	participantID = canonicalIMParticipantID(participantID)
	if participantID == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, evt := range b.pending[participantID] {
		if evt.RoomID == roomID && evt.ThreadRootID == threadRootID {
			return true
		}
	}
	return false
}

// PendingEvents returns a copy of the ordered bridge backlog for one
// participant. Inflight events are already owned by the source retry loop and
// are deliberately excluded to avoid showing the same event twice.
func (b *ParticipantBridge) PendingEvents(participantID string) []ParticipantEvent {
	participantID = canonicalIMParticipantID(participantID)
	if participantID == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]ParticipantEvent(nil), b.pending[participantID]...)
}

func (b *ParticipantBridge) enqueue(participantID string, evt ParticipantEvent) bool {
	participantID = canonicalIMParticipantID(participantID)
	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		b.flushOverflowCallbacks()
	}()
	if b.hasSeenOrInflightLocked(participantID, evt.MessageID) {
		return true
	}
	subs := b.subscribers[participantID]
	if len(subs) == 0 {
		b.addPendingLocked(participantID, evt)
		return false
	}

	sent := false
	for ch := range subs {
		select {
		case ch <- evt:
			sent = true
		default:
		}
	}
	if sent {
		b.markInflightLocked(participantID, evt)
		return true
	}
	b.addPendingLocked(participantID, evt)
	return false
}

func (b *ParticipantBridge) Ack(participantID, messageID string) {
	participantID = canonicalIMParticipantID(participantID)
	messageID = strings.TrimSpace(messageID)
	if participantID == "" || messageID == "" {
		return
	}
	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		b.flushOverflowCallbacks()
	}()
	if inflight := b.inflight[participantID]; inflight != nil {
		delete(inflight, messageID)
		if len(inflight) == 0 {
			delete(b.inflight, participantID)
		}
	}
	b.removePendingLocked(participantID, messageID)
	b.markSeenLocked(participantID, messageID)
	b.drainPendingLocked(participantID)
}

// drainPendingLocked refills active subscribers after a consumer acknowledges
// an event. This matters when a consumer was temporarily backpressured: once
// the subscriber channel filled, enqueue stored later events in pending, and
// the acknowledgement is the first reliable signal that capacity is available
// again without forcing the consumer to replace its subscription.
func (b *ParticipantBridge) drainPendingLocked(participantID string) {
	pending := append([]ParticipantEvent(nil), b.pending[participantID]...)
	if len(pending) == 0 {
		return
	}
	delete(b.pending, participantID)
	subs := b.subscribers[participantID]
	for _, evt := range pending {
		if b.hasSeenOrInflightLocked(participantID, evt.MessageID) {
			continue
		}
		sent := false
		for ch := range subs {
			select {
			case ch <- evt:
				sent = true
			default:
			}
		}
		if sent {
			b.markInflightLocked(participantID, evt)
			continue
		}
		b.addPendingLocked(participantID, evt)
	}
}

func (b *ParticipantBridge) Requeue(participantID string, evt ParticipantEvent) {
	participantID = canonicalIMParticipantID(participantID)
	if participantID == "" {
		return
	}
	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		b.flushOverflowCallbacks()
	}()
	if messageID := strings.TrimSpace(evt.MessageID); messageID != "" {
		if inflight := b.inflight[participantID]; inflight != nil {
			delete(inflight, messageID)
			if len(inflight) == 0 {
				delete(b.inflight, participantID)
			}
		}
	}
	b.addPendingLocked(participantID, evt)
}

func (b *ParticipantBridge) addPendingLocked(participantID string, evt ParticipantEvent) {
	if b.hasSeenOrInflightLocked(participantID, evt.MessageID) || b.hasPendingLocked(participantID, evt.MessageID) {
		return
	}
	pending := append(b.pending[participantID], evt)
	if overflow := len(pending) - maxPendingParticipantEventsPerParticipant; overflow > 0 {
		// The bridge is the last in-process buffer before the binding worker.
		// Keep the overflowed events on the bridge; every caller unlocks through
		// flushOverflowCallbacks, which runs their lifecycle callbacks outside
		// the mutex. A void return makes it impossible to silently discard the
		// overflow slice at a new call site.
		b.overflowed = append(b.overflowed, pending[:overflow]...)
		pending = pending[overflow:]
	}
	b.pending[participantID] = pending
}

// flushOverflowCallbacks runs overflow callbacks after the bridge mutex has been
// released. It re-locks only to detach the current batch, so callbacks may
// safely call back into the bridge or persist the outbox transition.
func (b *ParticipantBridge) flushOverflowCallbacks() {
	b.mu.Lock()
	overflowed := b.overflowed
	b.overflowed = nil
	b.mu.Unlock()
	runOverflowCallbacks(overflowed)
}

// runOverflowCallbacks prefers the overflow-specific callback. OnDropped remains
// a fallback for callers that only supplied the older lifecycle callback; the
// outbox path always sets OnOverflow, so overflow never deletes a shared row.
func runOverflowCallbacks(events []ParticipantEvent) {
	for _, evt := range events {
		if evt.OnOverflow != nil {
			evt.OnOverflow()
			continue
		}
		if evt.OnDropped != nil {
			evt.OnDropped()
		}
	}
}

func (b *ParticipantBridge) markInflightLocked(participantID string, evt ParticipantEvent) {
	messageID := strings.TrimSpace(evt.MessageID)
	if messageID == "" || b.hasSeenLocked(participantID, messageID) {
		return
	}
	if b.inflight[participantID] == nil {
		b.inflight[participantID] = make(map[string]ParticipantEvent)
	}
	b.inflight[participantID][messageID] = evt
	b.removePendingLocked(participantID, messageID)
}

func (b *ParticipantBridge) hasSeenOrInflightLocked(participantID, messageID string) bool {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return false
	}
	if b.hasSeenLocked(participantID, messageID) {
		return true
	}
	_, ok := b.inflight[participantID][messageID]
	return ok
}

func (b *ParticipantBridge) hasPendingLocked(participantID, messageID string) bool {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return false
	}
	for _, evt := range b.pending[participantID] {
		if strings.TrimSpace(evt.MessageID) == messageID {
			return true
		}
	}
	return false
}

func (b *ParticipantBridge) removePendingLocked(participantID, messageID string) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return
	}
	pending := b.pending[participantID]
	for idx := 0; idx < len(pending); {
		if strings.TrimSpace(pending[idx].MessageID) == messageID {
			pending = append(pending[:idx], pending[idx+1:]...)
			continue
		}
		idx++
	}
	if len(pending) == 0 {
		delete(b.pending, participantID)
		return
	}
	b.pending[participantID] = pending
}

func (b *ParticipantBridge) hasSeenLocked(participantID, messageID string) bool {
	if messageID == "" {
		return false
	}
	_, ok := b.seen[participantID][messageID]
	return ok
}

func (b *ParticipantBridge) markSeenLocked(participantID, messageID string) {
	if messageID == "" {
		return
	}
	if b.seen[participantID] == nil {
		b.seen[participantID] = make(map[string]struct{})
	}
	b.seen[participantID][messageID] = struct{}{}
}

func messageEventForParticipant(room Room, sender User, message Message, participantID string) ParticipantEvent {
	if IsScionRemoteReviewNotice(message) {
		sender = User{ID: message.Event.ActorID, Name: "Scion", Role: "system"}
	}
	threadRootID := threadRootID(message)
	chatType := chatTypeForRoom(room)
	mentions := mentionsForParticipant(message.Mentions, participantID)
	mentioned := len(mentions) > 0 || (!room.IsDirect && (room.NotifyAllAgents || room.UsesUnreadNotifications()))
	if room.IsOnDemand() && canonicalIMUserID(participantID) == canonicalIMUserID(room.ManagerID) {
		// Manager is the implicit addressee of human input. Preserve the actual
		// message/mentions, but mark it addressed for downstream runtime routing.
		mentioned = true
		mentions = nil
		for _, mention := range message.Mentions {
			mentions = append(mentions, mention.ID)
		}
	}
	text := textForParticipantEvent(message, participantID)
	attempt := taskmeta.Attempt(message.Metadata)
	directFiles, _ := message.Metadata["local_file_paths"].(bool)
	event := ParticipantEvent{
		DirectFiles:       directFiles && room.CloudAgent == nil,
		MemoryUserID:      message.MemoryUserID,
		MemoryText:        message.Content,
		ResourceSelection: apitypes.ResourceSelectionFromMetadata(message.Metadata),
		RoomManager:       room.IsOnDemand() && canonicalIMUserID(participantID) == canonicalIMUserID(room.ManagerID),
		TaskAttempt:       attempt,
		TaskID:            roomExecutionTaskID(room, message),
		MessageID:         message.ID,
		RoomID:            room.ID,
		Locale:            room.Locale,
		Channel:           "csgclaw",
		ChatID:            room.ID,
		ChatType:          chatType,
		ThreadRootID:      threadRootID,
		Sender: ParticipantSender{
			Role:        sender.Role,
			ID:          sender.ID,
			Username:    sender.Name,
			DisplayName: sender.Name,
			Description: sender.Description,
		},
		SenderID:      sender.ID,
		Text:          text,
		Attachments:   cloneMessageAttachments(message.Attachments),
		Timestamp:     fmt.Sprintf("%d", message.CreatedAt.UnixMilli()),
		Mentions:      mentions,
		Mentioned:     mentioned,
		ThreadContext: participantThreadContext(room, threadRootID),
		Context: ParticipantMessageContext{
			Channel:   "csgclaw",
			Account:   strings.TrimSpace(participantID),
			ChatID:    room.ID,
			ChatType:  chatType,
			TopicID:   threadRootID,
			SenderID:  sender.ID,
			MessageID: message.ID,
			Mentioned: mentioned,
			Raw: map[string]string{
				"room_id":        room.ID,
				"thread_root_id": threadRootID,
			},
		},
	}
	cmd, commandOK, commandErr := slashcommand.Parse(strings.TrimSpace(text))
	reset := commandErr == nil && commandOK && slashcommand.IsNewConversationCommand(cmd) && event.ResourceSelection == nil
	if room.UsesUnreadNotifications() && !reset {
		event.NotificationOnly = true
		event.Text = ""
		event.MemoryText = ""
		event.MemoryUserID = ""
		event.Attachments = nil
		event.ResourceSelection = nil
		event.ThreadContext = nil
	}
	return event

}

func roomExecutionTaskID(room Room, message Message) string {
	if !room.IsOnDemand() {
		return ""
	}
	return taskmeta.ID(message.Metadata)
}

func textForParticipantEvent(message Message, participantID string) string {
	content := message.Content
	if message.Event != nil && message.Event.Key == ScionIssueMentionEventKey {
		return fmt.Sprintf("Scion issue %s\n\n%s", message.Event.Title, content)
	}
	if ScionReviewNoticeNumber(message) > 0 {
		return fmt.Sprintf("Scion review %s\n\n%s", message.Event.Title, content)
	}
	userID := userIDForParticipantID(participantID)
	if content == "" || userID == "" || HasMentionTagForUser(content, userID) {
		return content
	}
	for _, mention := range message.Mentions {
		if canonicalIMUserID(mention.ID) == userID {
			names := make(map[string]string, len(message.Mentions))
			for _, other := range message.Mentions {
				names[normalizeMentionName(other.Name)] = canonicalIMUserID(other.ID)
			}
			return replaceMentionNameWithTag(content, mentionForUserID(mention, userID), names)
		}
	}
	return content
}

func participantActionTextForEvent(message Message, participantID, text string) string {
	text = strings.TrimSpace(text)
	userID := userIDForParticipantID(participantID)
	if text == "" || userID == "" || HasMentionTagForUser(text, userID) || !messageMentionsParticipant(message, participantID) {
		return text
	}
	return text + " " + mentionTagForParticipant(message, participantID)
}

func messageMentionsParticipant(message Message, participantID string) bool {
	userID := userIDForParticipantID(participantID)
	if userID == "" {
		return false
	}
	for _, mention := range message.Mentions {
		if canonicalIMUserID(mention.ID) == userID {
			return true
		}
	}
	return HasMentionTagForUser(message.Content, userID)
}

func ensureParticipantMentioned(evt *ParticipantEvent, participantID string) {
	if evt == nil {
		return
	}
	userID := userIDForParticipantID(participantID)
	if userID == "" {
		return
	}
	for _, mention := range evt.Mentions {
		if canonicalIMUserID(mention) == userID {
			evt.Context.Mentioned = true
			return
		}
	}
	evt.Mentions = append(evt.Mentions, userID)
	evt.Context.Mentioned = true
}

func mentionTagForParticipant(message Message, participantID string) string {
	userID := userIDForParticipantID(participantID)
	for _, mention := range message.Mentions {
		if canonicalIMUserID(mention.ID) == userID {
			return fmt.Sprintf(`<at user_id="%s">%s</at>`, strings.TrimSpace(userID), mentionDisplayName(mention))
		}
	}
	return fmt.Sprintf(`<at user_id="%s">%s</at>`, strings.TrimSpace(userID), strings.TrimSpace(userID))
}

func replaceMentionNameWithTag(content string, mention Mention, names map[string]string) string {
	candidates := mentionNameCandidates(mention)
	if len(candidates) == 0 {
		return content
	}
	tag := fmt.Sprintf(`<at user_id="%s">%s</at>`, strings.TrimSpace(mention.ID), mentionDisplayName(mention))
	var out strings.Builder
	last := 0
	visitMentionHandles(content, func(name string) string {
		if id := names[name]; id != "" {
			return id
		}
		if _, ok := candidates[name]; ok {
			return mention.ID
		}
		return ""
	}, func(start, end int, userID string) {
		if userID != mention.ID {
			return
		}
		out.WriteString(content[last:start])
		out.WriteString(tag)
		last = end
	})
	if last == 0 {
		return content
	}
	out.WriteString(content[last:])
	return out.String()
}

func mentionNameCandidates(mention Mention) map[string]struct{} {
	candidates := make(map[string]struct{}, 2)
	if name := normalizeMentionName(mention.Name); name != "" {
		candidates[name] = struct{}{}
	}
	if idName := trimLocalIdentityPrefixes(mention.ID); idName != "" {
		candidates[strings.ToLower(idName)] = struct{}{}
	}
	return candidates
}

func normalizeMentionName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimPrefix(value, "@")
	return value
}

func mentionDisplayName(mention Mention) string {
	if name := strings.TrimSpace(mention.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(mention.ID); id != "" {
		return id
	}
	return "user"
}

func participantThreadContext(room Room, rootMessageID string) *ParticipantThreadContext {
	rootMessageID = strings.TrimSpace(rootMessageID)
	if rootMessageID == "" {
		return nil
	}
	state, ok := threadStateByRoot(room.Threads, rootMessageID)
	if !ok {
		return nil
	}
	return &ParticipantThreadContext{
		RootMessageID: rootMessageID,
		Context:       cloneMessages(state.Context),
		Summary:       state.Summary,
	}
}

func (e ParticipantEvent) MarshalJSONLine() ([]byte, error) {
	data, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// LatestOnDemandHuman identifies the last published user instruction, including
// thread replies. Task events and Agent messages cannot authorize a restart.
func (s *Service) LatestOnDemandHuman(roomID string) (string, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if room := s.rooms[roomID]; room != nil {
		for i := len(room.Messages) - 1; i >= 0; i-- {
			m := room.Messages[i]
			if !m.Pending && onDemandHumanMessage(*room, s.users[m.SenderID], m) {
				return m.ID, m.CreatedAt
			}
		}
	}
	return "", time.Time{}
}

// Human intake is separate from agent-to-agent notifications. Unknown roles
// are not treated as human, so a missing runtime identity cannot cause fanout.
func onDemandHumanMessage(room Room, sender User, message Message) bool {
	if room.IsDirect || !room.IsOnDemand() || message.Event != nil ||
		(message.Kind != MessageKindMessage && message.Kind != "") || IsAgentActivityMessage(message) {
		return false
	}
	if canonicalIMUserID(sender.ID) != canonicalIMUserID(message.SenderID) || !containsUserIDInRoom(room, sender.ID) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(sender.Role)) {
	case "admin", "human", "user":
		return true
	default:
		return false
	}
}

func shouldNotifyParticipant(room Room, sender User, message Message, participantID string) bool {
	if IsScionCommentEvent(message) || IsAgentActivityMessage(message) || MessageCompaction(message) != nil {
		return false
	}
	userID := userIDForParticipantID(participantID)
	if IsScionRemoteReviewNotice(message) {
		task := room.ScionRemoteTasks[ScionIssueNoticeNumber(message)]
		return isScionInboxNotice(message) && room.IsScion() && !room.Archived && containsUserIDInRoom(room, participantID) &&
			userID == canonicalIMUserID(room.CoordinatorID) && messageMentionsParticipant(message, participantID) &&
			task.State == "review" && message.ID == scionRemoteReviewID(task) && message.Event.ActorID == task.MemberID
	}
	if canonicalIMUserID(message.SenderID) == userID && !(room.IsScion() && IsScionSuccessor(message)) && !(room.IsOnDemand() && message.Event != nil && message.Event.Key == "task_feedback") {
		return false
	}
	if !containsUserIDInRoom(room, participantID) {
		return false
	}
	if room.IsScion() {
		if room.Archived || !autonomousInboxEntry(message) {
			return false
		}
		// Agent prose can refer to future owners without addressing them.
		// Keep explicit issue notices and human-directed requests unchanged.
		if room.Flow == nil && !humanRole(strings.ToLower(strings.TrimSpace(sender.Role))) && !IsScionCommentNotice(message) && message.Event == nil {
			return message.ScionRecipientID != "" && canonicalIMUserID(message.ScionRecipientID) == userID
		}
		if IsScionHandoff(message) || isScionMentionEvent(message.Event) {
			// Never route on a quoted @ or markup in remote comment text.
			for _, id := range message.Event.TargetIDs {
				if canonicalIMUserID(id) == userID {
					return true
				}
			}
			return false
		}
		if len(message.Mentions) > 0 || IsScionCommentNotice(message) {
			return messageMentionsParticipant(message, participantID)
		}
		if !humanRole(strings.ToLower(strings.TrimSpace(sender.Role))) {
			return false
		}
		recipient := message.ScionRecipientID
		if recipient == "" {
			recipient = ScionRoomCoordinator(room)
		}
		return canonicalIMUserID(recipient) == userID
	}
	if room.IsOnDemand() && !room.IsDirect {
		manager := canonicalIMUserID(room.ManagerID)
		if manager == "" {
			return false
		}
		if onDemandHumanMessage(room, sender, message) {
			// Human @worker is a request for the manager, not direct dispatch.
			return userID == manager
		}
		if message.Event != nil {
			return ((userID == manager && message.Event.Key == "task_feedback") || (canonicalIMUserID(message.SenderID) == manager && message.Event.Key == "task_assigned")) && messageMentionsParticipant(message, participantID)
		}
		if message.Kind != MessageKindMessage && message.Kind != "" {
			return false
		}
		if canonicalIMUserID(message.SenderID) != manager {
			return userID == manager && len(message.Mentions) > 0
		}
		// Manager task-scoped relays are validated by the API bridge; other
		// mentions in ordinary prose are not new work assignments.
		taskID := taskmeta.ID(message.Metadata)
		return taskID != "" && messageMentionsParticipant(message, participantID)
	}
	if room.ScionRepository != "" && IsScionCommentNotice(message) {
		return messageMentionsParticipant(message, participantID)
	}
	return room.IsDirect || room.IsAutonomous() || room.NotifyAllAgents || messageMentionsParticipant(message, participantID)
}

func mentionsForParticipant(mentions []Mention, participantID string) []string {
	if len(mentions) == 0 {
		return nil
	}
	userID := userIDForParticipantID(participantID)
	result := make([]string, 0, len(mentions))
	for _, mention := range mentions {
		if canonicalIMUserID(mention.ID) == userID {
			result = append(result, userID)
		}
	}
	return result
}

func mentionForUserID(mention Mention, userID string) Mention {
	mention.ID = canonicalIMUserID(userID)
	return mention
}

func chatTypeForRoom(room Room) string {
	if room.IsDirect {
		return "direct"
	}
	return "group"
}
