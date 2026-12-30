package im

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"strings"

	"csgclaw/internal/apitypes"
)

var ErrScionWorkSourceUnavailable = errors.New("the task's source message is unavailable")

// Resolve topics created by older versions without rewriting room history.
func scionTopicID(source string) string {
	return fmt.Sprintf("scion-topic-%x", sha256.Sum256([]byte(source)))
}

func scionTopicForSource(room *Room, source string) string {
	if !room.IsScion() || source == "" {
		return ""
	}
	i := messageIndexByID(room.Messages, source)
	if i < 0 {
		return ""
	}
	if thread := threadRootID(room.Messages[i]); thread != "" {
		return thread
	}
	if root := scionTopicID(source); messageIndexByID(room.Messages, root) >= 0 {
		return root
	}
	if number := ScionIssueNoticeNumber(room.Messages[i]); number > 0 {
		return scionLinkedTopic(room, number)
	}
	if threadIndexByRoot(room.Threads, source) >= 0 {
		return source
	}
	for _, work := range room.ScionWork {
		if work.ThreadRootID == source {
			return source
		}
	}
	return ""
}

// Older rooms could link work created from a comment to the private inbox
// event itself. Follow those links to the visible request, even across retries.
func scionLinkedTopic(room *Room, number int) string {
	for remaining := len(room.ScionIssueLinks); remaining > 0; remaining-- {
		root := room.ScionIssueLinks[number].ThreadRootID
		if root == "" {
			return ""
		}
		i := messageIndexByID(room.Messages, root)
		if i < 0 {
			return ""
		}
		m := room.Messages[i]
		if ScionIssueNoticeNumber(m) <= 0 {
			return root
		}
		number = ScionIssueNoticeNumber(m)
	}
	return ""
}

func (s *Service) ScionIssueTopic(roomID string, number int) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if room := s.rooms[roomID]; room != nil {
		return scionLinkedTopic(room, number)
	}
	return ""
}

func (s *Service) ScionReplyTopic(roomID, source string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if room := s.rooms[roomID]; room != nil {
		return scionTopicForSource(room, source)
	}
	return ""
}

// Link new work to an existing conversation message. The coordinator's reply
// is authored by the coordinator; recording work never sends a chat message.
func (s *Service) ScionWorkTopic(roomID, source string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil {
		return "", ErrRoomNotFound
	}
	if !room.IsScion() || source == "" {
		return "", nil
	}
	topic := scionWorkTopic(room, source)
	if topic == "" {
		return "", ErrScionWorkSourceUnavailable
	}
	return topic, nil
}

func scionWorkTopic(room *Room, source string) string {
	if root := scionTopicForSource(room, source); root != "" {
		return root
	}
	i := messageIndexByID(room.Messages, source)
	if source == "" || i < 0 {
		return ""
	}
	notice := room.Messages[i]
	if IsScionRemoteReviewNotice(notice) {
		return ""
	}
	if !IsScionCommentNotice(notice) {
		return source
	}
	// A first mention on an existing issue has no room topic yet. Use the
	// public entry for that exact comment, never the Agent's inbox notice.
	number := ScionIssueNoticeNumber(notice)
	commentID, _ := notice.Metadata[ScionCommentIDKey].(string)
	if number <= 0 || commentID == "" || notice.Event == nil || notice.Event.Key != ScionIssueMentionEventKey {
		return ""
	}
	label := fmt.Sprintf("#%d", number)
	for j := i - 1; j >= 0; j-- {
		entry := room.Messages[j]
		if entry.Event != nil && entry.Event.Key == ScionIssueCommentEventKey && entry.Event.Title == label &&
			entry.SenderID == notice.SenderID && entry.Metadata[ScionCommentIDKey] == commentID {
			return entry.ID
		}
	}
	return ""
}

// Record only the first task topic and the last verified review number.
// Subsequent issue notifications and handoffs must not move work to a new topic.
func (s *Service) LinkScionIssue(roomID string, number int, source string, review int) error {
	return s.updateScionLink(roomID, number, source, review, nil, nil)
}

// RetireScionExecution prevents old instructions from waking a previous
// worker. A human stop applies to all recipients, including queued workers.
func (s *Service) RetireScionExecution(roomID string, number int, owner, restartSource string) error {
	return s.retireScionExecution(roomID, number, owner, restartSource, "")
}

func (s *Service) RecordScionStop(roomID string, number int, source string) error {
	return s.retireScionExecution(roomID, number, "", "", source)
}

func (s *Service) retireScionExecution(roomID string, number int, owner, restartSource, stopSource string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() || room.Flow != nil || number <= 0 || owner == "" && stopSource == "" {
		return fmt.Errorf("invalid Scion execution")
	}
	previous := room.ScionIssueLinks
	link := previous[number]
	if restartSource != "" && link.RestartSourceID == restartSource || stopSource != "" && link.StopSourceID == stopSource {
		return nil
	}
	sequenceAutonomousMessages(room)
	if restartSource != "" {
		link.RestartSourceID = restartSource
	}
	link.StopSourceID = stopSource
	link.RetiredOwner = canonicalIMParticipantID(owner)
	link.RetiredThrough = room.AutonomousState.Sequence
	room.ScionIssueLinks = maps.Clone(previous)
	if room.ScionIssueLinks == nil {
		room.ScionIssueLinks = make(map[int]apitypes.ScionIssueLink)
	}
	room.ScionIssueLinks[number] = link
	if err := s.saveRoomLocked(*room); err != nil {
		room.ScionIssueLinks = previous
		return err
	}
	return nil
}

// A shared topic can be retired only when all its issues were stopped.
func retiredScionMessage(room *Room, actor string, message Message) bool {
	if !room.IsScion() || message.RoomSequence == 0 {
		return false
	}
	number := ScionIssueNoticeNumber(message)
	if IsScionHandoff(message) {
		number = ScionHandoffIssue(message)
	}
	if number == 0 {
		thread := threadRootID(message)
		if thread == "" {
			return false
		}
		for n, link := range room.ScionIssueLinks {
			if link.ThreadRootID == thread {
				if number != 0 && (link.StopSourceID == "" || room.ScionIssueLinks[number].StopSourceID != link.StopSourceID) {
					return false
				}
				if link.StopSourceID != "" && message.RoomSequence > link.RetiredThrough {
					return false
				}
				number = n
			}
		}
	}
	link := room.ScionIssueLinks[number]
	return (link.StopSourceID != "" || link.RetiredOwner == canonicalIMParticipantID(actor)) && message.RoomSequence <= link.RetiredThrough
}

// RecordScionReceipt replaces the receipt for one delivery. Clearing it
// preserves the live review reference and the original task topic.
func (s *Service) RecordScionReceipt(roomID string, number int, review int, receipt string) error {
	return s.updateScionLink(roomID, number, "", review, &apitypes.ScionIssueLink{Receipt: receipt}, nil)
}

// RecordScionDelivery persists the verified review target with its receipt.
func (s *Service) RecordScionDelivery(roomID string, number int, review int, receipt, target string) error {
	return s.RecordScionTarget(roomID, number, target, "", "", review, receipt)
}

// RecordScionPendingReview saves only public references before the remote
// request. A fresh claim must supply its own run ID and fencing token.
func (s *Service) RecordScionPendingReview(roomID string, number, review int, target string, pending apitypes.ScionPendingReview) error {
	return s.updateScionLink(roomID, number, "", review, &apitypes.ScionIssueLink{
		TargetBranch: target, PendingReview: pending,
	}, nil)
}

func (s *Service) RecordScionTarget(roomID string, number int, target, revision, source string, review int, receipt string) error {
	if receipt == "" && review == 0 {
		return s.updateScionTarget(roomID, number, target, revision, source)
	}
	return s.updateScionLink(roomID, number, "", review, &apitypes.ScionIssueLink{
		Receipt: receipt, TargetBranch: target, TargetRevision: revision, TargetSource: source,
	}, nil)
}

func (s *Service) updateScionTarget(roomID string, number int, target, revision, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() || room.Flow != nil || number <= 0 {
		return fmt.Errorf("invalid Scion repository issue")
	}
	previous := room.ScionIssueLinks
	link := previous[number]
	link.TargetBranch, link.TargetRevision, link.TargetSource = target, revision, source
	if link == previous[number] {
		return nil
	}
	room.ScionIssueLinks = make(map[int]apitypes.ScionIssueLink, len(previous)+1)
	maps.Copy(room.ScionIssueLinks, previous)
	room.ScionIssueLinks[number] = link
	if err := s.saveRoomLocked(*room); err != nil {
		room.ScionIssueLinks = previous
		return err
	}
	return nil
}

// Confirm only the version read with this receipt. A late verdict must not
// bless a new claim or a replacement review.
func (s *Service) ConfirmScionRevision(roomID string, number int, previous apitypes.ScionIssueLink, head string, revision int) error {
	next := previous
	next.VerifiedHead, next.VerifiedRevision = head, revision
	return s.updateScionLink(roomID, number, "", previous.Review, &next, &previous)
}

func (s *Service) RecordScionLandedHead(roomID string, number int, previous apitypes.ScionIssueLink, receipt, head string) error {
	return s.updateScionLink(roomID, number, "", previous.Review, &apitypes.ScionIssueLink{Receipt: receipt, LandedHead: head}, &previous)
}

func (s *Service) updateScionLink(roomID string, number int, source string, review int, receipt, expected *apitypes.ScionIssueLink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() || room.Flow != nil || number <= 0 {
		return fmt.Errorf("invalid Scion repository issue")
	}
	previous := room.ScionIssueLinks
	link := previous[number]
	if expected != nil && *expected != link {
		return fmt.Errorf("Scion delivery changed while verifying the landed review")
	}
	if link.ThreadRootID == "" && source != "" {
		link.ThreadRootID = scionWorkTopic(room, source)
	}
	// Only a fresh human request can resume work after a manual stop. Keep
	// the watermark so the previous instructions stay ineligible for tools.
	if link.StopSourceID != "" && review == 0 && source != "" {
		if i := messageIndexByID(room.Messages, source); i >= 0 {
			m := room.Messages[i]
			if m.RoomSequence > link.RetiredThrough && humanRole(s.users[m.SenderID].Role) && publicAutonomousMessage(m) {
				link.StopSourceID = ""
			}
		}
	}
	if receipt != nil {
		if receipt.Receipt != link.Receipt || review != link.Review {
			link.VerifiedHead, link.VerifiedRevision = "", 0
		}
		if receipt.VerifiedHead != "" {
			link.VerifiedHead, link.VerifiedRevision = receipt.VerifiedHead, receipt.VerifiedRevision
		}
		link.Receipt, link.LandedHead = receipt.Receipt, receipt.LandedHead
		// A claim can clear its delivery receipt while a previously submitted
		// review remains live. Keep that review identity so release and reclaim
		// still resolve to the same target and review.
		if review > 0 || receipt.Receipt != "" || receipt.PendingReview.Head != "" {
			link.Review = review
			link.PendingReview = receipt.PendingReview
		}
		if receipt.TargetBranch != "" {
			link.TargetBranch = receipt.TargetBranch
		}
		if receipt.TargetRevision != "" {
			link.TargetRevision = receipt.TargetRevision
		}
		if receipt.TargetSource != "" {
			link.TargetSource = receipt.TargetSource
		}
	} else if review > 0 {
		if review != link.Review {
			link.VerifiedHead, link.VerifiedRevision = "", 0
			link.LandedHead = ""
		}
		link.Review = review
	}
	if link == previous[number] {
		return nil
	}
	room.ScionIssueLinks = make(map[int]apitypes.ScionIssueLink, len(previous)+1)
	maps.Copy(room.ScionIssueLinks, previous)
	room.ScionIssueLinks[number] = link
	if err := s.saveRoomLocked(*room); err != nil {
		room.ScionIssueLinks = previous
		return err
	}
	return nil
}

// Only the current coordinator sends the wrap-up to main chat. Resolve the
// human from the stored task topic; older room work falls back to its creator.
func (s *Service) ReportScionResult(roomID, actor, topic, source string, pending bool, body string) (Message, error) {
	s.mu.RLock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() || strings.TrimSpace(body) == "" || room.Archived ||
		s.defaultScionCoordinatorLocked(*room, ScionRoomCoordinator(*room)) != s.resolveRoomUserIDLocked(actor) {
		s.mu.RUnlock()
		return Message{}, fmt.Errorf("a Scion coordinator and report body are required")
	}
	if topic == "" {
		topic = scionWorkTopic(room, source)
	}
	user := room.CreatedBy
	for _, message := range room.Messages {
		if humanRole(s.users[message.SenderID].Role) && (message.ID == topic || scionTopicID(message.ID) == topic) {
			user = message.SenderID
			break
		}
	}
	valid := containsUserIDInRoom(*room, user) && humanRole(s.users[user].Role)
	s.mu.RUnlock()
	if !valid || topic == "" {
		return Message{}, fmt.Errorf("no active human requester or task topic for this report")
	}
	reportID := fmt.Sprintf("scion-report-%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%t", topic, actor, pending))))
	return s.DeliverMessage(DeliverMessageRequest{RoomID: roomID, SenderID: actor, MentionID: user, MessageID: reportID, Content: body})
}
