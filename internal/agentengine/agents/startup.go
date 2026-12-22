package agents

import "context"

// Startup gates exist only while restoring the configured roster. Normal
// stops, reconfiguration and archive operations keep their admission rules.
func (s *Controller) markStartingLocked(id string) {
	if s.startingAtBoot == nil {
		s.startingAtBoot = make(map[string]chan struct{})
	}
	if s.startingAtBoot[id] == nil {
		s.startingAtBoot[id] = make(chan struct{})
	}
}

func (s *Controller) PrepareManagerStartup() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.markStartingLocked(ManagerUserID)
}

func (s *Controller) FinishManagerStartup() { s.finishBootAgent(ManagerUserID) }

func (s *Controller) finishBootAgent(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if done := s.startingAtBoot[id]; done != nil {
		close(done)
		delete(s.startingAtBoot, id)
	}
}

// WaitForStartup waits for the attempt, not for an indefinitely healthy Agent.
// The normal runtime inspection after this wait reports failed starts.
func (s *Controller) WaitForStartup(ctx context.Context, id string) error {
	if err := s.checkSkillRecovery(id); err != nil {
		return err
	}
	s.mu.RLock()
	done := s.startingAtBoot[CanonicalID(id)]
	s.mu.RUnlock()
	if done == nil {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return ctx.Err()
	}
}
