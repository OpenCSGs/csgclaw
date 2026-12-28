package codex

import (
	"strings"

	"csgclaw/internal/diagnostics"
)

// ModelTurnFailure isolates early HTTP requests by native ID until the
// app-server confirms the turn. A new waiter always gets fresh observers.
func (r *Runtime) ModelTurnFailure(agentID, threadID, turnID string) *diagnostics.TurnFailure {
	threadID, turnID = strings.TrimSpace(threadID), strings.TrimSpace(turnID)
	if threadID == "" || turnID == "" || len(threadID) > 256 || len(turnID) > 256 {
		return nil
	}
	_, live := r.nativeTurnOwner(agentID, threadID, turnID)
	if live == nil {
		return nil
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	active := live.turnContexts[threadID]
	if active.failures == nil || active.ctx.Err() != nil || active.waiter != live.turnWaiters[threadID] {
		return nil
	}
	expected := active.waiter.currentTurnID()
	if expected != "" && expected != turnID {
		return nil
	}
	if _, terminal := active.waiter.terminalResult(); terminal {
		return nil
	}
	if observer := active.failures[turnID]; observer != nil {
		return observer
	}
	if expected == "" && len(active.failures) >= 8 {
		return nil
	}
	observer := &diagnostics.TurnFailure{}
	active.failures[turnID] = observer
	return observer
}

// nativeTurnOwner finds the unique runtime that owns the Agent's active thread
// and turn. A pending start may own the thread before its native ID is known.
func (r *Runtime) nativeTurnOwner(agentID, threadID, turnID string) (*appServerManager, *liveSession) {
	manager, ok := r.currentSessionManager().(*appServerManager)
	if !ok {
		return nil, nil
	}
	agentID = canonicalRuntimeAgentID(agentID)
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	var owner *liveSession
	for _, live := range manager.sessions {
		if live.spec.AgentID != agentID {
			continue
		}
		live.mu.Lock()
		waiter := live.turnWaiters[threadID]
		matches := waiter != nil && waiter.matchesTurn(turnID)
		live.mu.Unlock()
		if !matches {
			continue
		}
		if owner != nil && owner != live {
			return nil, nil
		}
		owner = live
	}
	return manager, owner
}
