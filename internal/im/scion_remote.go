package im

import (
	"errors"
	"maps"
	"slices"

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

func (s *Service) RecordScionRemoteTask(id string, number int, task apitypes.ScionRemoteTask) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	room := s.rooms[id]
	if room == nil || !room.IsScion() || room.Flow != nil || number <= 0 {
		return errors.New("invalid Scion task room")
	}
	previous := room.ScionRemoteTasks
	old := previous[number]
	if old.Attempt > task.Attempt || old.Attempt == task.Attempt && (!old.Active() || old.ID != "" && task.ID != old.ID) {
		return errors.New("stale Scion task")
	}
	room.ScionRemoteTasks = maps.Clone(previous)
	if room.ScionRemoteTasks == nil {
		room.ScionRemoteTasks = map[int]apitypes.ScionRemoteTask{}
	}
	room.ScionRemoteTasks[number] = task
	if err := s.saveRoomLocked(*room); err != nil {
		room.ScionRemoteTasks = previous
		return err
	}
	s.publishRoomEventLocked(EventTypeRoomUpdated, s.presentRoomLocked(*room, room.Locale))
	return nil
}
