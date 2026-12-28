package api

import (
	"errors"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/computeruse"
)

type desktopTurnKey struct {
	room, agent, lease string
}

type desktopLease struct {
	key    desktopTurnKey
	active func() bool
}

// The MCP request identifies the agent and room, but not the thread. Never
// guess which of several simultaneous turns issued a request.
func (h *Handler) desktopTurn(room, agent string) *desktopLease {
	registry, ok := h.participantWork.(participantWorkReader)
	if !ok {
		return nil
	}
	participant := h.agentPlatformParticipant(agent)
	if participant == "" {
		return nil
	}
	var lease string
	for _, w := range registry.ActiveWorkForParticipant(participant) {
		if w.RoomID != room || w.LeaseID == "" {
			continue
		}
		if lease != "" {
			return nil
		}
		lease = w.LeaseID
	}
	if lease == "" {
		return nil
	}
	return &desktopLease{key: desktopTurnKey{room, agent, lease}, active: func() bool {
		for _, w := range registry.ActiveWorkForParticipant(participant) {
			if w.RoomID == room && w.LeaseID == lease {
				return w.StopState != apitypes.ParticipantWorkStopStateRequested && w.StopState != apitypes.ParticipantWorkStopStateStopped
			}
		}
		return false
	}}
}

var errDesktopStopped = errors.New("the user stopped desktop sharing; do not request it again in this turn. Ask the user to start sharing manually if needed")

type desktopTurnBlock struct {
	active func() bool
	cause  error
}

// Serialize stopping with request creation so queued tool calls cannot post
// another approval between revocation and recording the user's decision.
func (s *computerUseApprovalStore) stop(session *computeruse.Session, room, share string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopLocked(session, room, share)
}
func (s *computerUseApprovalStore) stopLocked(session *computeruse.Session, room, share string) error {
	if share == "" {
		return computeruse.ErrShareChanged
	}
	if err := session.Stop(room, share); err != nil {
		return err
	}
	bound := s.boundID == share && len(s.boundTurns) > 0
	if bound {
		s.blockTurnsLocked(s.boundTurns, desktopTurnKey{}, errDesktopStopped)
	}
	if !bound || s.unidentifiedShareID == share {
		s.blockTurnsLocked(nil, desktopTurnKey{room: room}, errDesktopStopped)
	}
	s.boundID, s.boundTurns, s.unidentifiedShareID = "", nil, ""
	return nil
}

func (s *computerUseApprovalStore) blockTurnsLocked(turns []*desktopLease, unknown desktopTurnKey, cause error) {
	if s.stopped == nil {
		s.stopped = make(map[desktopTurnKey]desktopTurnBlock)
	}
	for key, block := range s.stopped {
		if !block.active() {
			delete(s.stopped, key)
		}
	}
	for _, turn := range turns {
		s.stopped[turn.key] = desktopTurnBlock{turn.active, cause}
	}
	if unknown.room != "" {
		until := time.Now().Add(30 * time.Minute)
		if errors.Is(cause, errDesktopApprovalTimedOut) {
			// With no reliable turn identity, briefly suppress retries for this room and agent.
			until = time.Now().Add(time.Minute)
		}
		s.stopped[unknown] = desktopTurnBlock{func() bool { return time.Now().Before(until) }, cause}
	}
}

type computerUseWaiter struct {
	*computerUseApproval
	turn *desktopLease
}

func (r *computerUseApproval) join(turn *desktopLease) *computerUseWaiter {
	w := &computerUseWaiter{r, turn}
	r.waiters[w] = struct{}{}
	return w
}

// liveTurns returns active leases and whether any waiter lacks an identifiable turn.
// Snapshot the waiting turns before binding. Session callbacks run under the
// session lock and must never consult the mutable approval store.
func (r *computerUseApproval) liveTurns() ([]*desktopLease, bool) {
	var turns []*desktopLease
	unknown := false
	for w := range r.waiters {
		if w.turn == nil {
			unknown = true
		} else if w.turn.active() {
			turns = append(turns, w.turn)
		}
	}
	return turns, unknown
}

func (s *computerUseApprovalStore) bindLocked(session *computeruse.Session, room, share string, turns ...*desktopLease) error {
	if len(turns) == 0 || s.boundID == share {
		return nil
	}
	active := func() bool {
		for _, turn := range turns {
			if turn.active() {
				return true
			}
		}
		return false
	}
	if err := session.BindTurn(room, share, active); err != nil {
		return err
	}
	s.boundID, s.boundTurns = share, turns
	return nil
}
