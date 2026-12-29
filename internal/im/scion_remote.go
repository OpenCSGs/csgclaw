package im

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"csgclaw/internal/apitypes"
)

func (s *Service) SetScionRemoteMembers(id string, members []apitypes.ScionRemoteMember) (Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[id]
	if room == nil || room.Archived || !room.IsScion() || room.Flow != nil || !s.isScionAgentMemberLocked(room.Members, room.CoordinatorID) {
		return Room{}, errors.New("active Scion room and local coordinator required")
	}
	for _, task := range room.ScionRemoteTasks {
		if task.Active() && !slices.ContainsFunc(members, func(m apitypes.ScionRemoteMember) bool { return m.ID == task.MemberID }) {
			return Room{}, errors.New("cancel the remote task before removing its member")
		}
	}
	previous := *room
	room.ScionRemoteMembers = slices.Clone(members)
	room.Subtitle = formatRoomSubtitle(len(room.Members) + len(members))
	if err := s.saveRoomLocked(*room); err != nil {
		*room = previous
		return Room{}, err
	}
	result := s.presentRoomLocked(*room, room.Locale)
	s.publishRoomEventLocked(EventTypeRoomUpdated, result)
	return result, nil
}

const ScionRemoteReviewEventKey = "scion_remote_review_ready"

func IsScionRemoteReviewNotice(message Message) bool {
	return message.Event != nil && message.Event.Key == ScionRemoteReviewEventKey
}

func scionRemoteReviewID(task apitypes.ScionRemoteTask) string {
	return fmt.Sprintf("scion-remote-review-%s-%d", task.ID, task.Attempt)
}

// Store the review and its inbox entry together so reconnects can replay
// the notification without submitting another review.
func (s *Service) RecordScionRemoteTask(id string, number int, task apitypes.ScionRemoteTask) (Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[id]
	if room == nil || !room.IsScion() || room.Flow != nil || number <= 0 {
		return Message{}, errors.New("invalid Scion task room")
	}
	previous := *room
	old := room.ScionRemoteTasks[number]
	if old.Attempt > task.Attempt || old.Attempt == task.Attempt && (!old.Active() || old.ID != "" && task.ID != old.ID) {
		return Message{}, errors.New("stale Scion task")
	}
	room.ScionRemoteTasks = maps.Clone(previous.ScionRemoteTasks)
	if room.ScionRemoteTasks == nil {
		room.ScionRemoteTasks = map[int]apitypes.ScionRemoteTask{}
	}
	room.ScionRemoteTasks[number] = task
	var notice Message
	if task.State == "review" && task.Review > 0 && task.Commit != "" && !room.Archived &&
		room.ScionIssueLinks[number].StopSourceID == "" && s.isScionAgentMemberLocked(room.Members, room.CoordinatorID) {
		previous.AutonomousState = cloneAutonomousState(room.AutonomousState)
		notice = s.scionRemoteReviewNoticeLocked(room, number, task)
		s.assignAutonomousSequence(room, &notice)
		room.Messages = append(room.Messages, notice)
	}
	if err := s.saveRoomLocked(*room); err != nil {
		*room = previous
		return Message{}, err
	}
	s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	return notice, nil
}

func (s *Service) scionRemoteReviewNoticeLocked(room *Room, number int, task apitypes.ScionRemoteTask) Message {
	// The remote member is the actor. The local coordinator supplies the IM
	// identity for this system event and is its only recipient.
	body := fmt.Sprintf("Remote delivery for issue #%d is ready for review #%d at revision %s.", number, task.Review, task.Commit)
	notice := s.newMessage(scionRemoteReviewID(task), room.CoordinatorID, MessageKindEvent, body)
	notice.Event = &EventPayload{Key: ScionRemoteReviewEventKey, ActorID: task.MemberID, Title: fmt.Sprintf("#%d", number), TargetIDs: []string{room.CoordinatorID}}
	notice.Mentions = s.mentionsForUserIDs(notice.Event.TargetIDs)
	notice.Metadata = map[string]any{ScionIssueNoticeKey: strconv.Itoa(number), "review_number": task.Review, "revision": task.Commit}
	if topic := scionLinkedTopic(room, number); topic != "" {
		notice.RelatesTo = &MessageRelation{RelType: RelationTypeThread, EventID: topic}
	}
	markScionInboxNotice(room, &notice)
	return notice
}
