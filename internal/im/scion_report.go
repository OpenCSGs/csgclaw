package im

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"csgclaw/internal/utils"
)

// A handoff can span several agents without an issue, review or chat thread.
// Only server-authored events carry this reference. Always recheck the original
// message and room membership before addressing a human.
const ScionRequestKey = "scion_request_id"

func (s *Service) ScionRequester(roomID, source string) (request, member string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if room := s.rooms[roomID]; room != nil && room.IsScion() && !room.Archived {
		return s.scionRequesterLocked(room, source)
	}
	return "", ""
}

func (s *Service) scionRequesterLocked(room *Room, source string) (string, string) {
	seen := map[string]bool{}
	for source != "" && !seen[source] {
		seen[source] = true
		i := messageIndexByID(room.Messages, source)
		if strings.HasPrefix(source, "scion-topic-") {
			for j, m := range room.Messages {
				if humanRole(s.users[m.SenderID].Role) && scionTopicID(m.ID) == source {
					i = j
					break
				}
			}
		}
		if i < 0 {
			break
		}
		m := room.Messages[i]
		if publicAutonomousMessage(m) && humanRole(s.users[m.SenderID].Role) {
			if containsUserIDInRoom(*room, m.SenderID) {
				return m.ID, m.SenderID
			}
			break
		}
		source = threadRootID(m)
		if IsScionHandoff(m) {
			source, _ = m.Metadata[ScionRequestKey].(string)
			if source == "" {
				source = room.ScionIssueLinks[ScionHandoffIssue(m)].ThreadRootID
			}
		} else if n := ScionIssueNoticeNumber(m); n > 0 && m.Event != nil {
			source = room.ScionIssueLinks[n].ThreadRootID
		}
	}
	return "", ""
}

// Keep the turn ID of an automatic final so it replaces its progress row.
// Only an explicit wrap-up is keyed by the whole request. A subsequent
// verification event on a different part of the task can still need attention.
type scionReport struct {
	request, source string
	explicit        bool
}

func (s *Service) ReportScionResult(roomID, actor, topic, source string, pending bool, body string) (Message, error) {
	s.mu.RLock()
	room := s.rooms[roomID]
	sender := s.resolveRoomUserIDLocked(actor)
	if room == nil || !room.IsScion() || room.Archived || sender == "" || s.defaultScionCoordinatorLocked(*room, ScionRoomCoordinator(*room)) != sender || strings.TrimSpace(body) == "" {
		s.mu.RUnlock()
		return Message{}, fmt.Errorf("a Scion coordinator and report body are required")
	}
	if topic == "" {
		topic = source
	}
	request, user := s.scionRequesterLocked(room, topic)
	// Work imported without a human origin can still be reported in response
	// to a direct human question. Do not infer a recipient from the room owner.
	if user == "" && topic != source {
		if i := messageIndexByID(room.Messages, source); i >= 0 && humanRole(s.users[room.Messages[i].SenderID].Role) && publicAutonomousMessage(room.Messages[i]) {
			request, user = s.scionRequesterLocked(room, source)
		}
	}
	s.mu.RUnlock()
	if user == "" {
		return Message{}, fmt.Errorf("no active human requester for this report")
	}
	key := request
	if pending {
		key += "/" + source
	}
	id := fmt.Sprintf("scion-report-%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%t", key, sender, pending))))
	return s.DeliverMessage(DeliverMessageRequest{RoomID: roomID, SenderID: sender, MentionID: user, MessageID: id, Content: body,
		report: &scionReport{request: request, source: source, explicit: true}})
}

func (s *Service) scionHandoffReportLocked(room *Room, sender, source string) (*scionReport, string) {
	i := messageIndexByID(room.Messages, source)
	if i < 0 || room.Flow != nil {
		return nil, ""
	}
	m := room.Messages[i]
	if !IsScionHandoff(m) || IsScionSuccessor(m) || !slices.Contains(m.Event.TargetIDs, sender) ||
		s.defaultScionCoordinatorLocked(*room, ScionRoomCoordinator(*room)) != sender {
		return nil, ""
	}
	request, user := s.scionRequesterLocked(room, source)
	if user == "" {
		return nil, ""
	}
	return &scionReport{request: request, source: source}, user
}

// A tool may already have delivered the result during this turn. A room
// summary must never leak back into the issue or review that woke the lead.
// Keep an unaddressed worker recap private after a confirmed delivery. An
// explicit addressee or attachments still represent a separate message.
func (s *Service) scionTurnAnsweredLocked(room *Room, sender, source, member string) bool {
	i := messageIndexByID(room.Messages, source)
	if i < 0 {
		return false
	}
	input := room.Messages[i]
	lead := s.defaultScionCoordinatorLocked(*room, ScionRoomCoordinator(*room)) == sender
	if !lead && (member != "" || !IsScionHandoff(input)) {
		return false
	}
	for _, out := range room.Messages[i+1:] {
		if out.SenderID != sender {
			continue
		}
		if lead {
			if strings.HasPrefix(out.ID, "scion-report-") && out.Metadata["scion_report_source"] == source &&
				(member == "" || member == out.ScionRecipientID) && publicAutonomousMessage(out) {
				return true
			}
			continue
		}
		if !IsScionHandoff(out) {
			continue
		}
		if n := ScionHandoffIssue(input); n > 0 && ScionHandoffIssue(out) == n && out.Metadata["follow_up"] == "verify" {
			return true
		}
		revision, _ := input.Metadata["revision"].(string)
		if id, _ := input.Metadata[ScionRequestKey].(string); id != "" && out.Metadata[ScionRequestKey] == id &&
			revision != "" && out.Metadata["revision"] == revision && slices.Contains(out.Event.TargetIDs, input.SenderID) {
			return true
		}
	}
	return false
}

// Called inside the message write lock. Returning the original receipt must
// not publish another notification or replace it with a retry's wording.
func (s *Service) recordScionReportLocked(room *Room, message *Message, r *scionReport) (Message, bool) {
	for i := len(room.Messages) - 1; i >= 0; i-- {
		prev := room.Messages[i]
		if prev.SenderID != message.SenderID || prev.RelatesTo != nil || !publicAutonomousMessage(prev) {
			continue
		}
		if r.explicit && prev.ID == message.ID {
			return prev, true
		}
		if prev.Metadata["scion_report_request"] != r.request {
			continue
		}
		if !r.explicit && (prev.Metadata["scion_report_source"] == r.source || prev.Content == message.Content) {
			return prev, true
		}
	}
	message.Metadata = utils.OverlayAnyMap(message.Metadata, map[string]any{"scion_report_request": r.request, "scion_report_source": r.source})
	return Message{}, false
}
