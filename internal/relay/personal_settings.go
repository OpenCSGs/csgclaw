package relay

import "errors"

var ErrPersonalConnectionUnavailable = errors.New("personal connection unavailable for this account")

func (run *managedExecutor) awake() bool {
	if run == nil || run.wake == nil {
		return false
	}
	select {
	case <-run.wake.done:
		return false
	default:
		return true
	}
}

// UpdatePersonalSettings changes only local policy. Persist before making the
// new policy visible to the executor, keeping the existing socket and identity.
func (m *Manager) UpdatePersonalSettings(localID string, owner SiteCredentials, mode string, keepAwake *bool) (PersonalSettings, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil || m.boundSite == "" || owner.Site != m.boundSite || owner.User != m.boundUser || m.manifest.Removing[localID] || m.manifest.Deleted[localID] {
		return PersonalSettings{}, ErrPersonalConnectionUnavailable
	}
	for id, req := range m.manifest.Agents {
		if req.SourceAgentID != localID || req.Personal == nil || m.manifest.Pending[id] {
			continue
		}
		run := m.running[id]
		if run == nil {
			return PersonalSettings{}, ErrPersonalConnectionUnavailable
		}
		next := *req.Personal
		if mode != "" {
			if mode != ExecutionStandard && mode != ExecutionReadOnly {
				return PersonalSettings{}, errors.New("invalid execution mode")
			}
			next.ExecutionMode = mode
		}
		var acquired *wakeLock
		if keepAwake != nil {
			next.KeepAwake = *keepAwake
			if *keepAwake && !run.awake() {
				var err error
				acquired, err = acquireWakeLock(m.ctx)
				if err != nil {
					return PersonalSettings{}, err
				}
			}
		}
		previous := req
		req.Personal = &next
		m.manifest.Agents[id] = req
		if err := m.saveLocked(); err != nil {
			m.manifest.Agents[id] = previous
			if acquired != nil {
				acquired.release()
			}
			return PersonalSettings{}, err
		}
		run.personal = &next
		if acquired != nil || !next.KeepAwake {
			if run.wake != nil {
				run.wake.release()
			}
			run.wake = acquired
		}
		return next, nil
	}
	return PersonalSettings{}, ErrPersonalConnectionUnavailable
}
