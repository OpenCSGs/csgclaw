package im

import (
	"crypto/rand"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/utils"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

func cloneAutonomousState(state *apitypes.AutonomousState) *apitypes.AutonomousState {
	if state == nil {
		return nil
	}
	copy := *state
	copy.Receipts = append([]string(nil), state.Receipts...)
	if state.Cursors != nil {
		copy.Cursors = make(map[string]apitypes.AutonomousCursor, len(state.Cursors))
		for key, cursor := range state.Cursors {
			if cursor.Page != nil {
				page := *cursor.Page
				cursor.Page = &page
			}
			copy.Cursors[key] = cursor
		}
	}
	return &copy
}
func humanRole(role string) bool { return role == "admin" || role == "human" || role == "user" }
func publicAutonomousMessage(message Message) bool {
	return !message.Pending && message.Event == nil && (message.Kind == MessageKindMessage || message.Kind == "") && !IsAgentActivityMessage(message) &&
		(strings.TrimSpace(strings.ReplaceAll(message.Content, "\u200b", "")) != "" || len(message.Attachments) > 0)
}

func autonomousInboxEntry(message Message) bool {
	return publicAutonomousMessage(message) || IsScionRemoteReviewNotice(message) || IsScionHandoff(message) ||
		(isScionMentionEvent(message.Event) && IsScionCommentNotice(message))
}

// AutonomousTaskSource resolves a human request in the bound conversation.
// A thread can also refer to its root message. When that happens the root
// belongs to the same task as in the main chat.
func (s *Service) AutonomousTaskSource(roomID, thread, sourceID string) (Message, User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	if !ok || !room.UsesUnreadNotifications() {
		return Message{}, User{}, ErrRoomNotFound
	}
	for _, message := range room.Messages {
		if message.ID != sourceID || (threadRootID(message) != thread && message.ID != thread) {
			continue
		}
		sender := s.users[message.SenderID]
		if publicAutonomousMessage(message) && humanRole(sender.Role) {
			return PublicMessageView(message), sender, nil
		}
		break
	}
	return Message{}, User{}, fmt.Errorf("source_message_id must identify a human request in this conversation")
}

// PublicMessageView omits the private execution trace attached to legacy final
// replies. A public body must not expose another member's tool history.
func PublicMessageView(message Message) Message {
	message = cloneMessage(message)
	message.Metadata = utils.CloneAnyMapShallowNestedStringMaps(message.Metadata)
	message.Thread = nil
	for _, namespace := range []string{"csgclaw", "codex"} {
		if metadata, ok := message.Metadata[namespace].(map[string]any); ok {
			delete(metadata, "turn_progress")
		}
	}
	return message
}

func autonomousCursorKey(actor, thread string) string {
	return canonicalIMParticipantID(actor) + "\x00" + thread
}

// Sequences survive edits, member deletion and restart. Only public messages
// consume a sequence; private progress never becomes unread work.
func sequenceAutonomousMessages(room *Room) {
	if !room.UsesUnreadNotifications() {
		return
	}
	if room.AutonomousState == nil {
		room.AutonomousState = &apitypes.AutonomousState{}
	}
	for _, message := range room.Messages {
		if message.RoomSequence > room.AutonomousState.Sequence {
			room.AutonomousState.Sequence = message.RoomSequence
		}
	}
	for i := range room.Messages {
		if autonomousInboxEntry(room.Messages[i]) && room.Messages[i].RoomSequence == 0 {
			room.AutonomousState.Sequence++
			room.Messages[i].RoomSequence = room.AutonomousState.Sequence
		}
	}
}
func (s *Service) assignAutonomousSequence(room *Room, message *Message) {
	if !room.UsesUnreadNotifications() {
		return
	}
	sequenceAutonomousMessages(room)
	if autonomousInboxEntry(*message) && message.RoomSequence == 0 {
		if room.IsScion() && len(message.Mentions) == 0 &&
			humanRole(strings.ToLower(strings.TrimSpace(s.users[message.SenderID].Role))) {
			message.ScionRecipientID = s.defaultScionCoordinatorLocked(*room, ScionRoomCoordinator(*room))
		}
		room.AutonomousState.Sequence++
		message.RoomSequence = room.AutonomousState.Sequence
	}
}
func (s *Service) latestAutonomousHuman(room *Room) string {
	latest := ""
	for _, message := range room.Messages {
		if publicAutonomousMessage(message) && humanRole(s.users[message.SenderID].Role) {
			latest = message.ID
		}
	}
	return latest
}

// A stop notice is readable in the old worker's topic, but cannot start a
// fresh turn, including on reconnect or when polling for pending work.
const ScionStopNoticeKey = "scion_stop_notice"

func isScionStopNotice(message Message) bool {
	stop, _ := message.Metadata[ScionStopNoticeKey].(bool)
	return stop
}

func (s *Service) autonomousUnread(room *Room, actor, thread string, after uint64, forNotification bool) []Message {
	messages := []Message{}
	for _, message := range room.Messages {
		if message.Pending {
			continue
		}
		if room.IsScion() && isScionStopNotice(message) {
			if !forNotification && message.RoomSequence > after && threadRootID(message) == thread &&
				canonicalIMUserID(message.ScionRecipientID) == canonicalIMUserID(actor) {
				messages = append(messages, message)
			}
			continue
		}
		if message.RoomSequence > after && autonomousInboxEntry(message) && threadRootID(message) == thread &&
			s.eligibleUnreadSource(room, actor, message) {
			messages = append(messages, message)
		}
	}
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].RoomSequence < messages[j].RoomSequence })
	return messages
}

// Scion also checks the addressed member, including system notices stored
// under the coordinator's IM identity.
func (s *Service) eligibleUnreadSource(room *Room, actor string, message Message) bool {
	if room.IsScion() {
		return !retiredScionMessage(room, actor, message) && shouldNotifyParticipant(*room, s.users[message.SenderID], message, actor)
	}
	return canonicalIMUserID(message.SenderID) != canonicalIMUserID(actor)
}

// Admission remembers the offered unread watermark, not a turn budget. Reading
// is separate: silence leaves messages unread but cannot wake the same batch again.
func (s *Service) AdmitAutonomousNotification(roomID, sourceID, participantID string) (apitypes.UnreadNotification, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return apitypes.UnreadNotification{}, false, ErrRoomNotFound
	}
	if !room.UsesUnreadNotifications() {
		return apitypes.UnreadNotification{}, true, nil
	}
	if !containsUserIDInRoom(*room, participantID) {
		return apitypes.UnreadNotification{}, false, nil
	}
	previous := cloneAutonomousState(room.AutonomousState)
	sequenceAutonomousMessages(room)
	var source *Message
	for i := range room.Messages {
		if room.Messages[i].ID == sourceID {
			source = &room.Messages[i]
			break
		}
	}
	if source == nil || !autonomousInboxEntry(*source) || !s.eligibleUnreadSource(room, participantID, *source) {
		return apitypes.UnreadNotification{}, false, nil
	}
	if room.IsScion() && isScionStopNotice(*source) {
		return apitypes.UnreadNotification{}, false, nil
	}
	state := room.AutonomousState
	resumed := false
	latestHuman := s.latestAutonomousHuman(room)
	if state.SourceID != latestHuman {
		resumed = state.Paused
		state.SourceID = latestHuman
		state.Paused = false
	}
	if state.Paused {
		return apitypes.UnreadNotification{}, false, nil
	}
	thread := threadRootID(*source)
	key := autonomousCursorKey(participantID, thread)
	if state.Cursors == nil {
		state.Cursors = map[string]apitypes.AutonomousCursor{}
	}
	cursor, exists := state.Cursors[key]
	if !exists {
		// A new member starts at the first notification it actually receives. The
		// ingress buffer retains that earliest source while coalescing a burst.
		cursor.ReadThrough = source.RoomSequence - 1
		// A directed handoff can arrive before an earlier queued human turn
		// is admitted. Include already addressed work in the first batch.
		if room.IsScion() && IsScionHandoff(*source) {
			for _, m := range room.Messages {
				if m.RoomSequence > 0 && m.RoomSequence <= cursor.ReadThrough && threadRootID(m) == thread &&
					autonomousInboxEntry(m) && !isScionStopNotice(m) && s.eligibleUnreadSource(room, participantID, m) {
					cursor.ReadThrough = m.RoomSequence - 1
				}
			}
		}
		// Old releases persisted per-message receipts. Preserve their replay guard.
		for _, receipt := range state.Receipts {
			for _, message := range room.Messages {
				if receipt == message.ID+":"+canonicalIMParticipantID(participantID) && threadRootID(message) == thread && message.RoomSequence > cursor.NotifiedThrough {
					cursor.NotifiedThrough = message.RoomSequence
				}
			}
		}
	}
	unread := s.autonomousUnread(room, participantID, thread, cursor.ReadThrough, true)
	if len(unread) == 0 || unread[len(unread)-1].RoomSequence <= cursor.NotifiedThrough {
		if resumed {
			if err := s.saveRoomLocked(*room); err != nil {
				room.AutonomousState = previous
				return apitypes.UnreadNotification{}, false, err
			}
			s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
		}
		return apitypes.UnreadNotification{}, false, nil
	}
	var scionMentions []Message
	if room.IsScion() {
		for _, message := range unread {
			if message.RoomSequence > cursor.NotifiedThrough && (isScionInboxEvent(message) || IsScionHandoff(message)) && len(scionMentions) < 8 {
				scionMentions = append(scionMentions, PublicMessageView(message))
			}
		}
	}
	cursor.NotifiedThrough = unread[len(unread)-1].RoomSequence
	state.Cursors[key] = cursor
	if err := s.saveRoomLocked(*room); err != nil {
		room.AutonomousState = previous
		return apitypes.UnreadNotification{}, false, fmt.Errorf("persist unread notification: %w", err)
	}
	if resumed {
		s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	}
	return apitypes.UnreadNotification{RoomID: roomID, ParticipantID: canonicalIMParticipantID(participantID), ThreadRootID: thread, Count: len(unread), Through: cursor.NotifiedThrough, ScionMentions: scionMentions}, true, nil
}

func (s *Service) SetAutonomousTaskThreadResolver(resolve func(roomID, sourceID string) string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autonomousTaskThread = resolve
}

// AutonomousTaskThread finds the topic of the specific request that triggered a
// turn. Call the task store outside the IM lock.
func (s *Service) AutonomousTaskThread(roomID, sourceID string) string {
	if sourceID == "" {
		return ""
	}
	s.mu.RLock()
	resolve := s.autonomousTaskThread
	room := s.rooms[roomID]
	if room != nil && room.IsScion() {
		topic := scionTopicForSource(room, sourceID)
		s.mu.RUnlock()
		return topic
	}
	autonomous := room != nil && room.UsesUnreadNotifications()
	s.mu.RUnlock()
	if !autonomous || resolve == nil {
		return ""
	}
	return resolve(roomID, sourceID)
}

// HasAutonomousReply checks whether the participant already published the same
// answer to this room and thread during the current turn.
func (s *Service) HasAutonomousReply(roomID, participantID, thread, excludeID, content string, startedAt time.Time) bool {
	content = strings.TrimSpace(content)
	if content == "" || startedAt.IsZero() {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil {
		return false
	}
	senderID := canonicalIMUserID(participantID)
	for _, message := range room.Messages {
		if !message.CreatedAt.Before(startedAt) && message.ID != excludeID && publicAutonomousMessage(message) &&
			canonicalIMUserID(message.SenderID) == senderID && threadRootID(message) == thread &&
			strings.TrimSpace(message.Content) == content {
			return true
		}
	}
	return false
}

func (s *Service) unreadRoomLocked(roomID, participantID, thread string) (*Room, error) {
	room, ok := s.rooms[roomID]
	if !ok {
		return nil, ErrRoomNotFound
	}
	if !room.UsesUnreadNotifications() {
		return nil, fmt.Errorf("unread consumption requires an autonomous room")
	}
	if !containsUserIDInRoom(*room, participantID) {
		return nil, fmt.Errorf("participant is not a room member")
	}
	if thread != "" {
		found := false
		for _, message := range room.Messages {
			if message.ID == thread && threadRootID(message) == "" {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("thread root not found")
		}
	}
	return room, nil
}

// PendingAutonomousNotification snapshots new unread work without advancing
// either cursor. A notice accepted by a running model is not a read receipt.
func (s *Service) PendingAutonomousNotification(roomID, participantID, thread string, after uint64) (apitypes.UnreadNotification, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, err := s.unreadRoomLocked(roomID, participantID, thread)
	if err != nil || room.AutonomousState == nil || room.AutonomousState.Paused {
		return apitypes.UnreadNotification{}, false
	}
	// A related task topic can receive messages before its first turn is admitted.
	cursor := room.AutonomousState.Cursors[autonomousCursorKey(participantID, thread)]
	unread := s.autonomousUnread(room, participantID, thread, cursor.ReadThrough, true)
	if len(unread) == 0 {
		return apitypes.UnreadNotification{}, false
	}
	through := unread[len(unread)-1].RoomSequence
	if through <= max(after, cursor.NotifiedThrough) {
		return apitypes.UnreadNotification{}, false
	}
	return apitypes.UnreadNotification{
		RoomID: roomID, ParticipantID: canonicalIMParticipantID(participantID), ThreadRootID: thread,
		Count: len(unread), Through: through,
	}, true
}

// PrepareUnread never advances the read cursor. CLI stdout must succeed before
// AcknowledgeUnread; tool clients likewise acknowledge only a received page.
func (s *Service) PrepareUnread(roomID, participantID, thread string, limit int, peek bool) (apitypes.UnreadPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, err := s.unreadRoomLocked(roomID, participantID, thread)
	if err != nil {
		return apitypes.UnreadPage{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	previous := cloneAutonomousState(room.AutonomousState)
	sequenceAutonomousMessages(room)
	state := room.AutonomousState
	key := autonomousCursorKey(participantID, thread)
	cursor := state.Cursors[key]
	unread := s.autonomousUnread(room, participantID, thread, cursor.ReadThrough, false)
	page := apitypes.UnreadPage{UnreadNotification: apitypes.UnreadNotification{RoomID: roomID, ParticipantID: canonicalIMParticipantID(participantID), ThreadRootID: thread, Count: len(unread), Through: cursor.ReadThrough}, Messages: []apitypes.UnreadMessage{}}
	present := func(message Message) apitypes.UnreadMessage {
		user := s.users[message.SenderID]
		sender := apitypes.UnreadSender{ID: message.SenderID, Name: user.Name, Role: user.Role}
		if IsScionRemoteReviewNotice(message) {
			sender = apitypes.UnreadSender{ID: message.Event.ActorID, Name: "Scion", Role: "system"}
		}
		return apitypes.UnreadMessage{Message: PublicMessageView(s.presentMessageLocked(*room, message, "")), Sender: sender}
	}
	if thread != "" {
		for _, message := range room.Messages {
			if message.ID == thread {
				root := present(message)
				page.Root = &root
				break
			}
		}
	}
	existing := !peek && cursor.Page != nil && time.Now().Before(cursor.Page.ExpiresAt)
	bytes := 0
	for _, message := range unread {
		if existing {
			if message.RoomSequence > cursor.Page.Through {
				break
			}
		} else if len(page.Messages) >= limit || (len(page.Messages) > 0 && bytes >= 512*1024) {
			break
		}
		visible := present(message)
		raw, _ := json.Marshal(visible)
		bytes += len(raw)
		page.Messages = append(page.Messages, visible)
		page.Through = message.RoomSequence
	}
	page.HasMore = len(page.Messages) < len(unread)
	if peek || (len(page.Messages) == 0 && !existing) {
		return page, nil
	}
	if existing {
		page.Token = cursor.Page.Token
		page.Through = cursor.Page.Through
	} else {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return apitypes.UnreadPage{}, err
		}
		page.Token = hex.EncodeToString(nonce[:])
		cursor.Page = &apitypes.UnreadPageReceipt{Token: page.Token, Through: page.Through, ExpiresAt: time.Now().Add(5 * time.Minute)}
	}
	if state.Cursors == nil {
		state.Cursors = map[string]apitypes.AutonomousCursor{}
	}
	state.Cursors[key] = cursor
	if err := s.saveRoomLocked(*room); err != nil {
		room.AutonomousState = previous
		return apitypes.UnreadPage{}, err
	}
	return page, nil
}
func (s *Service) AcknowledgeUnread(request apitypes.UnreadAck) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, err := s.unreadRoomLocked(request.RoomID, request.ParticipantID, request.ThreadRootID)
	if err != nil {
		return err
	}
	if room.AutonomousState == nil || request.Token == "" {
		return fmt.Errorf("unread page token is required")
	}
	key := autonomousCursorKey(request.ParticipantID, request.ThreadRootID)
	cursor := room.AutonomousState.Cursors[key]
	if cursor.LastAck == request.Token {
		return nil
	}
	if cursor.Page == nil || cursor.Page.Token != request.Token || time.Now().After(cursor.Page.ExpiresAt) {
		return fmt.Errorf("unread page expired or token does not match; read again")
	}
	previous := cloneAutonomousState(room.AutonomousState)
	if cursor.Page.Through > cursor.ReadThrough {
		cursor.ReadThrough = cursor.Page.Through
	}
	cursor.LastAck = request.Token
	cursor.Page = nil
	room.AutonomousState.Cursors[key] = cursor
	if err := s.saveRoomLocked(*room); err != nil {
		room.AutonomousState = previous
		return err
	}
	return nil
}

// AutonomousPauseWatermark captures the latest human message before a stop
// request can block on the runtime.
func (s *Service) AutonomousPauseWatermark(roomID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil || !room.UsesUnreadNotifications() {
		return "", false
	}
	return s.latestAutonomousHuman(room), true
}

// PauseAutonomousRoom applies a successful stop only if no new human message
// arrived while the runtime was canceling the turn.
func (s *Service) PauseAutonomousRoom(roomID, sourceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return ErrRoomNotFound
	}
	if !room.UsesUnreadNotifications() || s.latestAutonomousHuman(room) != sourceID {
		return nil
	}
	previous := cloneAutonomousState(room.AutonomousState)
	sequenceAutonomousMessages(room)
	room.AutonomousState.SourceID = sourceID
	room.AutonomousState.Paused = true
	if err := s.saveRoomLocked(*room); err != nil {
		room.AutonomousState = previous
		return err
	}
	s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	return nil
}
