package im

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"csgclaw/internal/apitypes"
)

var ErrUnfinishedFlowStageOwner = errors.New("cannot remove an owner of an unfinished collaboration stage")

// ScionTurnIssue describes the last activity recorded in this room. Scion
// remains authoritative for the live issue state and claim.
type ScionTurnIssue struct {
	Number          int    `json:"number"`
	Title           string `json:"title,omitempty"`
	ThreadRootID    string `json:"thread_root_id,omitempty"`
	LastAction      string `json:"last_action,omitempty"`
	StoppedByUser   bool   `json:"stopped_by_user,omitempty"`
	StopUnconfirmed bool   `json:"stop_unconfirmed,omitempty"`
}

// Passive activity is shared context, not an unread notification. Include
// the current topic and recent work so a new conversation can resolve a
// reference to an earlier task without replaying the room transcript.
func (s *Service) ScionIssueContext(roomID, sourceID string) []ScionTurnIssue {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() {
		return nil
	}
	topic := scionTopicForSource(room, sourceID)
	seen := make(map[int]bool)
	var issues []ScionTurnIssue
	for i := len(room.Messages) - 1; i >= 0; i-- {
		m := room.Messages[i]
		if m.Event == nil || m.Event.Key != "scion_issue_changed" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(m.Event.Title, "#"))
		if err != nil || n <= 0 || seen[n] {
			continue
		}
		seen[n] = true
		link := room.ScionIssueLinks[n]
		root := link.ThreadRootID
		if len(issues) >= 12 && (topic == "" || topic != root) {
			continue
		}
		title, _ := m.Metadata["issue_title"].(string)
		action, _ := m.Metadata["scion_action"].(string)
		unconfirmed, _ := m.Metadata["stop_unconfirmed"].(bool)
		issues = append(issues, ScionTurnIssue{
			Number: n, Title: outlineExcerpt(title, 120), ThreadRootID: root,
			LastAction: action, StoppedByUser: link.StopSourceID != "", StopUnconfirmed: unconfirmed,
		})
	}
	return issues
}

// A repository can be shared by several rooms. A review can also be reached
// through a different issue pointing at the same delivery.
func (s *Service) ScionFlowApprovalPending(repo string, issue int, commit string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	repo = strings.TrimPrefix(repo, "user/")
	for _, room := range s.rooms {
		if room.Flow == nil || strings.TrimPrefix(room.ScionRepository, "user/") != repo {
			continue
		}
		for _, item := range room.ScionWork {
			if item.Number != issue && (commit == "" || item.Commit != commit) {
				continue
			}
			if stage := room.Flow.Stage(item.Stage); stage != nil && stage.HumanReview && !stage.Approved {
				return true
			}
		}
	}
	return false
}

// RecordScionWork persists the assignment and its publication state. Scion owns
// issue state, dependencies, claims and progress.
func (s *Service) RecordScionWork(id, repo string, item apitypes.ScionWorkItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[id]
	if !ok || repo == "" || room.ScionRepository != repo || !(room.IsDirect || room.IsScion()) || item.Number <= 0 {
		return fmt.Errorf("invalid Scion workspace")
	}
	previous := room.ScionWork
	next := slices.Clone(previous)
	i := slices.IndexFunc(next, func(x apitypes.ScionWorkItem) bool { return x.Number == item.Number })
	if i < 0 {
		next = append(next, item)
	} else {
		old := next[i]
		if old.ThreadRootID != item.ThreadRootID || old.Path != item.Path || old.Stage != item.Stage ||
			old.Branch != item.Branch || old.Base != item.Base || old.DeliveryRound != item.DeliveryRound ||
			old.Review != 0 && (old.Review != item.Review || old.ReviewTarget != item.ReviewTarget) ||
			old.Commit != "" && old.Commit != item.Commit ||
			old.PublicationDigest != "" && item.Commit == "" && old.PublicationDigest != item.PublicationDigest {
			return fmt.Errorf("Scion work has changed")
		}
		next[i] = item
	}
	room.ScionWork = next
	if err := s.saveRoomLocked(*room); err != nil {
		room.ScionWork = previous
		return err
	}
	if room.Flow != nil {
		s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	}
	return nil
}

// ReopenFlowDelivery invalidates an accepted checkpoint and lets the owner
// amend the same issue and branch. On a retry, an open issue only invalidates
// a locally accepted delivery, which must have been closed before reopening.
func (s *Service) ReopenFlowDelivery(id string, issue int, transitioned bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[id]
	if room == nil || room.Flow == nil {
		return nil
	}
	i := slices.IndexFunc(room.ScionWork, func(w apitypes.ScionWorkItem) bool { return w.Number == issue })
	if i < 0 {
		return nil
	}
	item := room.ScionWork[i]
	stage := room.Flow.Stage(item.Stage)
	if stage == nil || item.Commit == "" || !transitioned && !apitypes.FlowAccepted(*stage, room.ScionWork) {
		return nil
	}
	oldFlow, oldWork := room.Flow, room.ScionWork
	room.Flow, room.ScionWork = apitypes.CloneFlow(oldFlow), slices.Clone(oldWork)
	room.Flow.Stage(item.Stage).Approved = false
	item.Base, item.Commit = item.Commit, ""
	item.Review, item.ReviewTarget, item.PendingClose, item.PublicationDigest = 0, "", false, ""
	item.DeliveryRound++
	room.ScionWork[i] = item
	if err := s.saveRoomLocked(*room); err != nil {
		room.Flow, room.ScionWork = oldFlow, oldWork
		return err
	}
	s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	return nil
}

// ApproveFlowStage records the human acceptance that releases downstream
// stages. It reports whether the approval is new so callers can notify once.
func (s *Service) ApproveFlowStage(id, stage string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[id]
	if !ok || room.Flow == nil || room.Archived {
		return false, fmt.Errorf("collaboration flow unavailable")
	}
	i := slices.IndexFunc(room.Flow.Stages, func(x apitypes.FlowStage) bool { return x.ID == stage })
	if i < 0 || !room.Flow.Stages[i].HumanReview {
		return false, fmt.Errorf("this stage does not need approval")
	}
	if room.Flow.Stages[i].Approved {
		return false, nil
	}
	if !slices.ContainsFunc(room.ScionWork, func(w apitypes.ScionWorkItem) bool { return w.Stage == stage && w.Commit != "" }) {
		return false, fmt.Errorf("the stage has no delivery to approve yet")
	}
	previous := room.Flow
	next := apitypes.CloneFlow(previous)
	next.Stages[i].Approved = true
	room.Flow = next
	if err := s.saveRoomLocked(*room); err != nil {
		room.Flow = previous
		return false, err
	}
	s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	return true, nil
}

const (
	ScionHandoffEventKey       = "scion_handoff"
	ScionIssueNoticeKey        = "scion_issue_notice"
	ScionCommentIDKey          = "scion_comment_id"
	ScionIssueCommentEventKey  = "scion_issue_commented"
	ScionReviewCommentEventKey = "scion_review_commented"
	ScionIssueMentionEventKey  = "scion_issue_mentioned"
	ScionReviewNoticeKey       = "scion_review_notice"
	ScionReviewMentionEventKey = "scion_review_mentioned"
)

// A transcript entry is passive, including when it describes an @ mention.
// The addressed notification uses the separate inbox event keys.
func IsScionCommentEvent(message Message) bool {
	return message.Event != nil && (message.Event.Key == ScionIssueCommentEventKey || message.Event.Key == ScionReviewCommentEventKey)
}

func ScionIssueNoticeNumber(message Message) int {
	raw, _ := message.Metadata[ScionIssueNoticeKey].(string)
	number, _ := strconv.Atoi(raw)
	return number
}

func ScionReviewNoticeNumber(message Message) int {
	if message.Event == nil || message.Event.Key != ScionReviewMentionEventKey {
		return 0
	}
	raw, _ := message.Metadata[ScionReviewNoticeKey].(string)
	number, _ := strconv.Atoi(raw)
	return number
}

func ScionReviewThreadID(message Message) int64 {
	raw, _ := message.Metadata["scion_reply_to_comment_id"].(string)
	if raw == "" {
		raw, _ = message.Metadata["scion_review_comment_id"].(string)
	}
	id, _ := strconv.ParseInt(raw, 10, 64)
	return id
}

func isScionMentionEvent(event *EventPayload) bool {
	return event != nil && (event.Key == ScionIssueMentionEventKey || event.Key == ScionReviewMentionEventKey)
}

func IsScionCommentNotice(message Message) bool {
	return !IsScionRemoteReviewNotice(message) && (ScionIssueNoticeNumber(message) > 0 || ScionReviewNoticeNumber(message) > 0)
}

// A handoff has no separate discussion post. The same visible event is
// the unread source for its validated recipients.
func IsScionHandoff(message Message) bool {
	if message.Event == nil {
		return false
	}
	if message.Event.Key == ScionHandoffEventKey {
		return true
	}
	if message.Event.Key != "scion_issue_changed" || len(message.Event.TargetIDs) != 1 {
		return false
	}
	return (message.Metadata["scion_action"] == "delivered" && message.Metadata["follow_up"] == "verify") ||
		(message.Metadata["scion_action"] == "assigned" && message.Metadata["follow_up"] == "claim")
}

// A dependency transition can wake the closer (e.g. the coordinator must
// assign a newly ready task). A normal message or manual handoff cannot.
func IsScionSuccessor(message Message) bool {
	return message.Event != nil && message.Event.Key == ScionHandoffEventKey &&
		message.Metadata["prerequisite"] != nil && ScionHandoffIssue(message) > 0 &&
		(message.Metadata["follow_up"] == "start" || message.Metadata["follow_up"] == "assign")
}

func ScionHandoffIssue(message Message) int {
	if !IsScionHandoff(message) {
		return 0
	}
	raw, _ := message.Metadata["handoff_issue"].(string)
	n, _ := strconv.Atoi(raw)
	return n
}

func isScionInboxEvent(message Message) bool {
	return isScionMentionEvent(message.Event) || IsScionRemoteReviewNotice(message)
}

var scionHandoffMentionPrefix = regexp.MustCompile(`^(?:<at\s+user_id="([^"]+)">[^<]*</at>|@([\pL\pM\pN._-]+))([ \t]+|\r?\n|$)`)

// ScionCoordinatorRequest resolves the current human request from the turn's
// stored source. A comment, handoff or quoted instruction cannot authorize
// cancellation. A newer human message in this discussion supersedes it.
func (s *Service) ScionCoordinatorRequest(roomID, coordinator, source string) (Message, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	return s.scionCoordinatorRequestLocked(room, coordinator, source)
}

// A coordinator may act on a correction read during the same turn. Require
// the original human sender, discussion and an acknowledged inbox page.
func (s *Service) ScionStopCorrection(roomID, coordinator, source, correction string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil || room.AutonomousState == nil {
		return false
	}
	coordinator = s.resolveRoomUserIDLocked(coordinator)
	original, ok := s.scionHumanRequestLocked(room, coordinator, source)
	if !ok {
		return false
	}
	latest, ok := s.scionCoordinatorRequestLocked(room, coordinator, correction)
	if !ok || original.SenderID != latest.SenderID || threadRootID(original) != threadRootID(latest) {
		return false
	}
	cursor := room.AutonomousState.Cursors[autonomousCursorKey(coordinator, threadRootID(original))]
	return latest.RoomSequence > original.RoomSequence && latest.RoomSequence <= cursor.ReadThrough
}

func (s *Service) scionHumanRequestLocked(room *Room, coordinator, source string) (Message, bool) {
	if room == nil || !room.IsScion() || room.Archived || room.CoordinatorID != coordinator || source == "" {
		return Message{}, false
	}
	i := messageIndexByID(room.Messages, source)
	if i < 0 {
		return Message{}, false
	}
	m := room.Messages[i]
	user := s.users[m.SenderID]
	if !humanRole(user.Role) || !containsUserIDInRoom(*room, user.ID) || !publicAutonomousMessage(m) ||
		!shouldNotifyParticipant(*room, user, m, coordinator) {
		return Message{}, false
	}
	return m, true
}

func (s *Service) scionCoordinatorRequestLocked(room *Room, coordinator, source string) (Message, bool) {
	m, ok := s.scionHumanRequestLocked(room, coordinator, source)
	if !ok {
		return Message{}, false
	}
	i := messageIndexByID(room.Messages, source)
	for _, newer := range room.Messages[i+1:] {
		if threadRootID(newer) == threadRootID(m) && publicAutonomousMessage(newer) && humanRole(s.users[newer.SenderID].Role) {
			return Message{}, false
		}
	}
	m = cloneMessage(m)
	if len(m.Mentions) == 1 {
		m.Content = scionHandoffMentionPrefix.ReplaceAllString(m.Content, "")
	}
	return m, true
}

// The recipients in the event determine routing. Normalize only the
// addressing at the start of the displayed comment, leaving the Scion
// comment and mentions inside its prose or code intact.
func (s *Service) scionHandoffText(message Message) string {
	byAlias := make(map[string]string)
	var tags []string
	for _, mention := range s.mentionsForUserIDs(message.Event.TargetIDs) {
		tags = append(tags, fmt.Sprintf(`<at user_id="%s">%s</at>`, mention.ID, mention.Name))
		for _, alias := range []string{mention.ID, trimLocalIdentityPrefixes(mention.ID), mention.Name} {
			alias = normalizeMentionName(alias)
			if previous, ok := byAlias[alias]; ok && previous != mention.ID {
				byAlias[alias] = ""
			} else {
				byAlias[alias] = mention.ID
			}
		}
	}
	if len(tags) == 0 {
		return message.Content
	}
	body := message.Content
	separator := "\n\n"
	for {
		match := scionHandoffMentionPrefix.FindStringSubmatch(body)
		if match == nil || byAlias[normalizeMentionName(match[1]+match[2])] == "" {
			break
		}
		separator = match[3]
		body = body[len(match[0]):]
		if strings.Contains(separator, "\n") {
			break // The next line is the start of the comment body.
		}
	}
	return strings.TrimSpace(strings.Join(tags, " ") + separator + body)
}

// Address a human who called on the coordinator or explicitly mentioned a Scion member.
// Agent handoffs and progress events keep their explicitly chosen recipients.
func (s *Service) scionReplyMentionLocked(room Room, sender, source string) string {
	if source == "" || room.ScionRepository == "" || room.IsDirect || room.Archived ||
		!s.isScionAgentMemberLocked(room.Members, sender) {
		return ""
	}
	i := messageIndexByID(room.Messages, source)
	if i < 0 {
		return ""
	}
	message := room.Messages[i]
	id := s.resolveRoomUserIDLocked(message.SenderID)
	if message.Event != nil || !humanRole(s.users[id].Role) || !containsUserIDInRoom(room, id) {
		return ""
	}
	if room.IsScion() {
		// Use the same captured recipient as unread admission, including when
		// the coordinator changes while an earlier turn is still running.
		if shouldNotifyParticipant(room, s.users[id], message, sender) {
			return id
		}
		return ""
	}
	// Repository-backed hosted plans predate the Scion room type.
	coordinator := room.CoordinatorID
	if coordinator == "" && room.Flow != nil && len(room.Flow.Stages) > 0 {
		coordinator = room.Flow.Stages[0].Owner
	}
	if coordinator == "" {
		coordinator = room.ManagerID
	}
	if s.resolveRoomUserIDLocked(coordinator) == sender {
		return id
	}
	return ""
}
