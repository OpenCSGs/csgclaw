package roomtask

import "csgclaw/internal/taskcore"

// DispatchGuard binds queued work to a specific dispatch, even for legacy
// messages that do not carry an attempt number in their metadata.
type DispatchGuard struct {
	svc                     *Service
	room, id, actor, parent string
	attempt                 int
	savedTools, savedTokens int64
	pending                 workerUsage
}

func (s *Service) WorkerDispatch(t taskcore.Task) *DispatchGuard {
	return &DispatchGuard{svc: s, parent: t.ParentID, room: t.RoomID, id: t.ID, actor: t.AssignedTo, attempt: t.Attempt}
}
func (g *DispatchGuard) Attempt() int { return g.attempt }

func (g *DispatchGuard) Current() bool {
	s := g.svc
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.Get(g.room, g.id)
	if !ok || s.closingRooms[g.room] || t.ParentID != g.parent || g.attempt <= 0 || !running(t) || t.RecoveryRequired || t.Attempt != g.attempt || t.AssignedTo != g.actor || (t.ClaimedBy != "" && t.ClaimedBy != g.actor) {
		return false
	}
	parent, ok := s.Get(g.room, t.ParentID)
	if !ok || parent.UserPaused || Terminal(parent.Status) || parent.Status == taskcore.StatusStopping || parent.RecoveryRequired {
		return false
	}
	r, err := s.members(g.room)
	return err == nil && worker(r, g.actor)
}
