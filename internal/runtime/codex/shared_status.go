package codex

import "time"

// AppServerStatus contains no Agent identifiers, prompts, environment or paths.
// It remains readable while a launch, shutdown or heartbeat is blocked.
type AppServerStatus struct {
	State            string     `json:"state"`
	PID              int        `json:"pid,omitempty"`
	Version          string     `json:"version,omitempty"`
	Agents           int        `json:"agents"`
	PendingAgents    int        `json:"pending_agents"`
	Restarts         int        `json:"restarts"`
	MissedHeartbeats int        `json:"missed_heartbeats"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	LastHeartbeat    *time.Time `json:"last_heartbeat,omitempty"`
	LastExitReason   string     `json:"last_exit_reason,omitempty"`
	LastExitAt       *time.Time `json:"last_exit_at,omitempty"`
	NextRestart      *time.Time `json:"next_restart,omitempty"`
}

// SharedRuntimeIncompatible is a local status read, never a synchronous probe.
func (r *Runtime) SharedRuntimeIncompatible() bool {
	m, ok := r.currentSessionManager().(*appServerManager)
	if !ok || m.shared == nil {
		return false
	}
	m.shared.statusMu.Lock()
	defer m.shared.statusMu.Unlock()
	return m.shared.status.State == "incompatible"
}

func (r *Runtime) AppServerStatus() AppServerStatus {
	m, ok := r.currentSessionManager().(*appServerManager)
	if !ok || m.shared == nil {
		return AppServerStatus{State: "idle"}
	}
	s := m.shared
	s.statusMu.Lock()
	status := s.status
	s.statusMu.Unlock()
	m.mu.RLock()
	if status.PID != 0 {
		status.Agents = len(m.sessions)
	}
	m.mu.RUnlock()
	return status
}

func (s *sharedServer) setState(state string, p *sharedProcess) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	h := &s.status
	h.State = state
	h.PendingAgents = len(s.pending)
	h.NextRestart = nil
	switch state {
	case "ready":
		if h.PendingAgents > 0 {
			h.State = "degraded"
		}
		if h.StartedAt != nil {
			h.Restarts++
		}
		h.StartedAt = &p.host.session.StartedAt
		h.PID = p.host.cmd.Process.Pid
		h.Version = codexServerVersion(p.host.serverInfo)
		h.MissedHeartbeats = 0
		h.LastHeartbeat = nil
	case "restarting":
		next := s.nextStart
		h.NextRestart = &next
		h.PID = 0
	case "exited", "stopped":
		h.PID = 0
		if p != nil && p.host.exitFailure != nil && p.host.exitFailure.RuntimeExit != nil {
			exit := p.host.exitFailure.RuntimeExit
			h.LastExitReason = exit.Reason
			h.LastExitAt = &exit.At
		}
	}
}
func (p *sharedProcess) heartbeat(misses int) {
	s := p.server
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status.PID != p.host.cmd.Process.Pid {
		return
	}
	s.status.MissedHeartbeats = misses
	if misses > 0 {
		s.status.State = "degraded"
		return
	}
	now := time.Now().UTC()
	s.status.LastHeartbeat = &now
	if s.status.PendingAgents == 0 {
		s.status.State = "ready"
	} else {
		s.status.State = "degraded"
	}
}
