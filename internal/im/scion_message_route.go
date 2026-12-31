package im

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"csgclaw/internal/utils"
)

// Resolve destinations from the bound turn and the addressed member, never
// from issue numbers in prose. A turn can discuss several numbered issues.
type ScionMessageRoute struct {
	ThreadRootID  string
	Issue         int
	Review        int
	ReviewReplyTo int64
	MentionID     string
}

type ScionIssueReplyWriter func(context.Context, string, string, int, string, string) error
type ScionReviewReplyWriter func(context.Context, string, string, ScionMessageRoute, string) error

func (s *Service) SetScionReviewReplyWriter(write ScionReviewReplyWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scionReviewReply = write
}

func (s *Service) SetScionIssueReplyWriter(write ScionIssueReplyWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scionIssueReply = write
}

// LeadingMentionID resolves an explicit address before the message is saved.
// A handle later in quoted material does not address the sender's message.
func (s *Service) LeadingMentionID(body string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.leadingMentionIDLocked(body)
}

func (s *Service) leadingMentionIDLocked(body string) string {
	text := strings.TrimSpace(body)
	var member string
	if m := mentionTagPattern.FindStringSubmatch(text); m != nil && strings.HasPrefix(text, m[0]) {
		member = m[1]
	} else if handle, ok := strings.CutPrefix(text, "@"); ok {
		_, member = matchMentionHandle(handle, func(name string) string {
			id := s.resolveUserIDLocked(name)
			if _, ok := s.users[id]; ok {
				return id
			}
			return ""
		})
	}
	return s.resolveUserIDLocked(member)
}

func (s *Service) scionAddresseeLocked(room *Room, member, body string) string {
	if member != "" {
		return s.resolveUserIDLocked(member)
	}
	id := s.leadingMentionIDLocked(body)
	if containsUserIDInRoom(*room, id) {
		return id
	}
	return ""
}

// Only an explicitly selected room message may create a thread. The scope
// used to read and acknowledge the input is independent of the destination.
func (s *Service) ScionMessageDestination(roomID, source, chosen, member, body string) (ScionMessageRoute, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() {
		return ScionMessageRoute{}, false, nil
	}
	dest, err := s.scionMessageRouteLocked(room, source, chosen, member, body)
	return dest, true, err
}

func (s *Service) scionMessageRouteLocked(room *Room, source, chosen, member, body string) (ScionMessageRoute, error) {
	dest := ScionMessageRoute{MentionID: s.scionAddresseeLocked(room, member, body)}
	human := containsUserIDInRoom(*room, dest.MentionID) && humanRole(s.users[dest.MentionID].Role)
	if chosen != "" {
		i := messageIndexByID(room.Messages, chosen)
		if i < 0 {
			return dest, errors.New("thread target not found in this room")
		}
		root := chosen
		if parent := threadRootID(room.Messages[i]); parent != "" {
			root = parent
		}
		j := messageIndexByID(room.Messages, root)
		if j < 0 || isScionInboxNotice(room.Messages[j]) || IsAgentActivityMessage(room.Messages[j]) {
			return dest, errors.New("choose a visible message in this room for discussion")
		}
		if !human {
			dest.ThreadRootID = root
		}
		return dest, nil
	}
	if human {
		return dest, nil
	}
	if i := messageIndexByID(room.Messages, source); i >= 0 {
		msg := room.Messages[i]
		if msg.Event != nil && msg.Event.Key == ScionIssueMentionEventKey {
			dest.Issue = ScionIssueNoticeNumber(msg)
		}
		if n := ScionReviewNoticeNumber(msg); n > 0 {
			dest.Review = n
			dest.ReviewReplyTo = ScionReviewThreadID(msg)
		}
	}
	return dest, nil
}

// Route automatic finals as well as explicit tool posts. The remote comment
// writer uses the sender's Scion credentials and runs outside the IM lock.
func (s *Service) routeScionFinal(ctx context.Context, req *DeliverMessageRequest) error {
	if req.ReplySourceID == "" || req.Transient {
		return nil
	}
	s.mu.RLock()
	room := s.rooms[req.RoomID]
	sender := s.resolveRoomUserIDLocked(req.SenderID)
	if room == nil || room.ScionRepository == "" || (!room.IsScion() && !room.IsDirect) || !s.isScionAgentMemberLocked(room.Members, sender) {
		s.mu.RUnlock()
		return nil
	}
	if room.IsDirect {
		i := messageIndexByID(room.Messages, req.ReplySourceID)
		if i < 0 || ScionReviewNoticeNumber(room.Messages[i]) <= 0 {
			s.mu.RUnlock()
			return nil
		}
	}
	member := s.scionAddresseeLocked(room, req.MentionID, req.Content)
	if member == "" {
		member = s.scionReplyMentionLocked(*room, sender, req.ReplySourceID)
	}
	if room.IsScion() && room.Flow == nil {
		text := strings.TrimSpace(req.Content)
		if len(req.Attachments)+len(req.AttachmentSources) == 0 &&
			(text == "<csgclaw-silent/>" || text == "\u200b" || text == "" ||
				s.scionTurnAnsweredLocked(room, sender, req.ReplySourceID, member)) {
			s.mu.RUnlock()
			privateScionActivity(req, "")
			return nil
		}
		if report, requester := s.scionHandoffReportLocked(room, sender, req.ReplySourceID); report != nil && (member == "" || member == requester) {
			req.report, member = report, requester
		}
	}
	dest, err := s.scionMessageRouteLocked(room, req.ReplySourceID, "", member, req.Content)
	write := s.scionIssueReply
	writeReview := s.scionReviewReply
	repository := room.ScionRepository
	thread := scionTopicForSource(room, req.ReplySourceID)
	text := strings.TrimSpace(req.Content)
	if (dest.Issue > 0 || dest.Review > 0) && dest.MentionID != "" {
		if m := scionHandoffMentionPrefix.FindStringSubmatch(text); m != nil && s.resolveUserIDLocked(m[1]+m[2]) == dest.MentionID && len(m[0]) < len(text) {
			text = strings.TrimSpace(text[len(m[0]):])
		}
	}
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	req.MentionID, req.ThreadRootID = dest.MentionID, dest.ThreadRootID
	if dest.Issue == 0 && dest.Review == 0 {
		return nil
	}
	if text != "" && text != "\u200b" && text != "<csgclaw-silent/>" {
		if dest.Review > 0 {
			if writeReview == nil {
				return fmt.Errorf("Scion review #%d comment delivery unavailable", dest.Review)
			}
			if err := writeReview(ctx, req.RoomID, sender, dest, text); err != nil {
				return err
			}
		} else if write == nil {
			return fmt.Errorf("Scion issue #%d comment delivery unavailable", dest.Issue)
		} else if err := write(ctx, req.RoomID, sender, dest.Issue, text, dest.MentionID); err != nil {
			return err
		}
	}
	meta := privateScionActivity(req, thread)
	if dest.Review > 0 {
		meta["scion_review_reply"] = strconv.Itoa(dest.Review)
	} else {
		meta["scion_issue_reply"] = strconv.Itoa(dest.Issue)
	}
	meta["scion_repository"] = repository
	return nil
}

// Keep the execution trace and local attachments without a visible chat copy.
func privateScionActivity(req *DeliverMessageRequest, thread string) map[string]any {
	req.MentionID, req.Content, req.ThreadRootID = "", "\u200b", thread
	req.report = nil
	req.Metadata = utils.CloneAnyMapShallowNestedStringMaps(req.Metadata)
	if req.Metadata == nil {
		req.Metadata = map[string]any{}
	}
	meta, _ := req.Metadata["csgclaw"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
		req.Metadata["csgclaw"] = meta
	}
	meta["delivery_kind"] = "activity"
	if progress, ok := meta["turn_progress"].(map[string]any); ok {
		meta["turn_progress"] = utils.OverlayAnyMap(utils.CloneAnyMap(progress), map[string]any{"private_output": true})
	}
	return meta
}

const scionInboxKind = "scion_issue_notification"

func isScionInboxNotice(m Message) bool {
	meta, _ := m.Metadata["csgclaw"].(map[string]any)
	return isScionInboxEvent(m) && meta["delivery_kind"] == scionInboxKind
}

// Stamp only new handoffs. Replaying an old comment keeps its original
// metadata so idempotency checks and the historical transcript still agree.
func markScionInboxNotice(room *Room, m *Message) {
	if !room.IsScion() || !isScionInboxEvent(*m) {
		return
	}
	if i := messageIndexByID(room.Messages, m.ID); i >= 0 && !isScionInboxNotice(room.Messages[i]) {
		return
	}
	if m.Metadata == nil {
		m.Metadata = map[string]any{}
	}
	meta, _ := m.Metadata["csgclaw"].(map[string]any)
	m.Metadata["csgclaw"] = utils.OverlayAnyMap(utils.CloneAnyMap(meta), map[string]any{"delivery_kind": scionInboxKind})
}

// Apply the same visibility rule to direct IM posts from a room Agent.
// Human-authored messages retain their explicitly chosen destination.
func (s *Service) scionPostedRelationLocked(room *Room, sender, member, body string, relation *MessageRelation) (*MessageRelation, error) {
	if !room.IsScion() || !s.isScionAgentMemberLocked(room.Members, sender) {
		return relation, nil
	}
	if relation != nil {
		if _, err := s.normalizeMessageRelationLocked(*room, relation); err != nil {
			return nil, err
		}
	}
	target := s.scionAddresseeLocked(room, member, body)
	if containsUserIDInRoom(*room, target) && humanRole(s.users[target].Role) {
		return nil, nil
	}
	if relation == nil {
		return nil, nil
	}
	if i := messageIndexByID(room.Messages, relation.EventID); i >= 0 && (isScionInboxNotice(room.Messages[i]) || IsAgentActivityMessage(room.Messages[i])) {
		return nil, errors.New("choose a visible topic for cross-issue discussion")
	}
	return relation, nil
}

// Local attachment URLs belong to the current workspace, never the remote issue.
func (s *Service) ScionIssueAttachments(roomID string, number int) []MessageAttachment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil || !room.IsScion() || !containsUserIDInRoom(*room, s.currentUserID) {
		return nil
	}
	var files []MessageAttachment
	id := strconv.Itoa(number)
	for _, m := range room.Messages {
		if len(m.Attachments) == 0 {
			continue
		}
		meta, _ := m.Metadata["csgclaw"].(map[string]any)
		if meta["scion_repository"] == room.ScionRepository && meta["scion_issue_reply"] == id {
			files = append(files, m.Attachments...)
		}
	}
	return files
}
