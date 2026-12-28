package roomtask

import "csgclaw/internal/taskcore"

// DispatchGuard binds queued work to a specific dispatch, even for legacy
// messages that do not carry an attempt number in their metadata.
type DispatchGuard struct {
	svc                          *Service
	room, id, actor, parent      string
	attempt                      int
	savedTools, savedTokens      int64
	savedCompleted, savedPending int64
}

func (s *Service) WorkerDispatch(t taskcore.Task) *DispatchGuard {
	return &DispatchGuard{svc: s, parent: t.ParentID, room: t.RoomID, id: t.ID, actor: t.AssignedTo, attempt: t.Attempt}
}
func (g *DispatchGuard) Attempt() int { return g.attempt }

func (g *DispatchGuard) Current() bool { return g.current(false) }

// An answer from the Manager may start a turn on a waiting task. An
// automatic continuation cannot stand in for that answer.
func (g *DispatchGuard) CanResume() bool { return g.current(true) }

func (g *DispatchGuard) current(resume bool) bool {
	s := g.svc
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.Get(g.room, g.id)
	if !ok || s.closingRooms[g.room] || t.ParentID != g.parent || g.attempt <= 0 || !running(t) || t.RecoveryRequired || t.Attempt != g.attempt || t.AssignedTo != g.actor || (t.ClaimedBy != "" && t.ClaimedBy != g.actor) {
		return false
	}
	if resume && (t.WaitingOnManager || len(t.WaitingOnMessageIDs) != 0) {
		return false
	}
	parent, ok := s.Get(g.room, t.ParentID)
	if !ok || parent.UserPaused || Terminal(parent.Status) || parent.Status == taskcore.StatusStopping || parent.RecoveryRequired {
		return false
	}
	r, err := s.members(g.room)
	return err == nil && worker(r, g.actor)
}
