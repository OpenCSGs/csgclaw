package im

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"csgclaw/internal/diagnostics"
	"csgclaw/internal/utils"
)

func turnProgressActive(progress map[string]any) bool {
	if progress == nil {
		return false
	}
	// waiting means the runtime is blocked on a user interaction while the
	// turn still owns its lease. It is active for UI state, not stale work.
	switch progress["status"] {
	case "running", "waiting":
		return true
	}
	return false
}

func turnProgressSupportsStop(progress map[string]any) bool {
	if progress == nil {
		return false
	}
	switch capabilities := progress["capabilities"].(type) {
	case []string:
		return slices.Contains(capabilities, "turn_stop_v1")
	case []any:
		for _, capability := range capabilities {
			if value, ok := capability.(string); ok && value == "turn_stop_v1" {
				return true
			}
		}
	}
	return false
}

func (s *Service) TurnProgressStoppable(roomID, requestID, thread, senderID string) bool {
	if s == nil {
		return false
	}
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	thread = strings.TrimSpace(thread)
	senderID = strings.TrimSpace(senderID)
	if roomID == "" || requestID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return false
	}
	resolvedSender := ""
	if senderID != "" {
		resolvedSender = s.resolveUserIDLocked(senderID)
	}
	for i := range room.Messages {
		message := room.Messages[i]
		progress := messageTurnProgress(message)
		if progress == nil || activitySourceID(message) != requestID || threadRootID(message) != thread {
			continue
		}
		if resolvedSender != "" && s.resolveUserIDLocked(message.SenderID) != resolvedSender {
			continue
		}
		if turnProgressSupportsStop(progress) {
			return true
		}
	}
	return false
}

func turnProgressTerminal(progress map[string]any) bool {
	if progress == nil {
		return false
	}
	switch progress["status"] {
	case "succeeded", "failed", "canceled", "cancelled", "interrupted":
		return true
	}
	return false
}

// preserveTerminalTurnProgress rejects a delayed active snapshot arriving after
// this same turn already reached a terminal status (for example a stop-request
// reconciliation racing a streaming update).
func preserveTerminalTurnProgress(previous, incoming Message) bool {
	old := messageTurnProgress(previous)
	next := messageTurnProgress(incoming)
	oldID, _ := old["id"].(string)
	nextID, _ := next["id"].(string)
	if old == nil || next == nil || oldID == "" || oldID != nextID {
		return false
	}
	return turnProgressTerminal(old) && turnProgressActive(next)
}

// interruptTurnProgress closes one active snapshot in place. Callers own the
// message mutation and must persist and publish the result. The revision bump
// is part of the contract: clients keep the newer progress snapshot.
func interruptTurnProgress(progress map[string]any) bool {
	if !turnProgressActive(progress) {
		return false
	}
	progress["status"] = "interrupted"
	if usage, ok := progress["usage"].(map[string]any); ok {
		usage["partial"] = true
	}
	endedAt := progress["updated_at"]
	if endedAt == nil || endedAt == "" {
		endedAt = progress["started_at"]
	}
	// ended_at records the last observed activity time so recovery/stopping
	// time is not charged to the turn duration.
	progress["ended_at"] = endedAt
	items, _ := progress["items"].([]any)
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		tool, _ := item["tool"].(map[string]any)
		if tool == nil {
			continue
		}
		switch tool["status"] {
		case "", "started", "running", "pending", "in_progress", "inProgress":
			tool["status"] = "interrupted"
		}
	}
	switch revision := progress["revision"].(type) {
	case float64:
		progress["revision"] = revision + 1
	case int:
		progress["revision"] = revision + 1
	case int64:
		progress["revision"] = revision + 1
	}
	return true
}

// A saved running snapshot belongs to a prior process. Never restart its clock
// or present its draft as a successful response after loading persisted rooms.
// Returns whether any persisted turn was changed so the caller can save it.
func interruptSavedTurnProgress(messages []Message) bool {
	changed := false
	for i := range messages {
		meta, _ := messages[i].Metadata["csgclaw"].(map[string]any)
		progress, _ := meta["turn_progress"].(map[string]any)
		if interruptTurnProgress(progress) {
			changed = true
		}
	}
	return changed
}

func cloneTurnProgressMap(progress map[string]any) map[string]any {
	raw, err := json.Marshal(progress)
	if err != nil {
		return nil
	}
	var cloned map[string]any
	if err := json.Unmarshal(raw, &cloned); err != nil {
		return nil
	}
	return cloned
}

// HasTurnProgress reports whether a message for this room turn has any
// persisted progress snapshot (active or already terminal). The stop endpoint
// uses it to make a repeated stop of an already reconciled turn idempotent
// instead of returning a misleading 404.
func (s *Service) HasTurnProgress(roomID, requestID, thread, senderID string) bool {
	if s == nil {
		return false
	}
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	thread = strings.TrimSpace(thread)
	senderID = strings.TrimSpace(senderID)
	if roomID == "" || requestID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return false
	}
	resolvedSender := ""
	if senderID != "" {
		resolvedSender = s.resolveUserIDLocked(senderID)
	}
	for i := range room.Messages {
		message := room.Messages[i]
		if activitySourceID(message) != requestID || threadRootID(message) != thread || messageTurnProgress(message) == nil {
			continue
		}
		if resolvedSender != "" && s.resolveUserIDLocked(message.SenderID) != resolvedSender {
			continue
		}
		return true
	}
	return false
}

// InterruptTurnProgress reconciles a persisted running turn when an explicit
// stop request finds no live lease. It requires the same advertised
// turn_stop_v1 capability that made the UI control visible, and never touches
// a live lease; the registry and stop API decide that first. The update is
// saved and published so every client converges and a refresh cannot rebuild
// a stop control for an inactive turn.
func (s *Service) InterruptTurnProgress(roomID, requestID, thread, senderID string) (bool, error) {
	if s == nil {
		return false, nil
	}
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	thread = strings.TrimSpace(thread)
	senderID = strings.TrimSpace(senderID)
	if roomID == "" || requestID == "" {
		return false, nil
	}
	operation := diagnostics.BeginOperation(context.Background(), "im.turn_progress_interrupt")
	defer operation.Finish()
	write := s.lockMessage(roomID, "", false, false)
	defer write.unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return false, nil
	}
	resolvedSender := ""
	if senderID != "" {
		resolvedSender = s.resolveUserIDLocked(senderID)
	}
	type progressUpdate struct {
		index    int
		message  Message
		metadata map[string]any
	}
	var updates []progressUpdate
	for i := range room.Messages {
		message := room.Messages[i]
		progress := messageTurnProgress(message)
		if !turnProgressActive(progress) || !turnProgressSupportsStop(progress) ||
			activitySourceID(message) != requestID || threadRootID(message) != thread {
			continue
		}
		if resolvedSender != "" && s.resolveUserIDLocked(message.SenderID) != resolvedSender {
			continue
		}
		cloned := cloneTurnProgressMap(progress)
		if !interruptTurnProgress(cloned) {
			continue
		}
		metadata := utils.CloneAnyMap(message.Metadata)
		csgclaw, _ := metadata["csgclaw"].(map[string]any)
		if csgclaw == nil {
			continue
		}
		csgclaw = utils.CloneAnyMap(csgclaw)
		csgclaw["turn_progress"] = cloned
		metadata["csgclaw"] = csgclaw
		updated := message
		updated.Metadata = metadata
		updates = append(updates, progressUpdate{index: i, message: updated, metadata: metadata})
	}
	if len(updates) == 0 {
		return false, nil
	}
	if write.id != "" {
		for _, update := range updates {
			if err := write.commit(room, sessionEdit{at: update.index, message: update.message}, false, operation); err != nil {
				return false, err
			}
			s.rebuildThreadStatesLocked(room)
			presented := s.presentMessageLocked(*room, room.Messages[update.index], "")
			s.publishMessageCreatedLocked(roomID, update.message.SenderID, presented, MessageUpdate)
		}
		return true, nil
	}
	delete(s.cursors, room.ID)
	previousMetadata := make([]map[string]any, len(updates))
	for i, update := range updates {
		previousMetadata[i] = room.Messages[update.index].Metadata
		room.Messages[update.index].Metadata = update.metadata
	}
	previousThreads := room.Threads
	s.rebuildThreadStatesLocked(room)
	var saveErr error
	if room.CloudAgent != nil && s.statePath != "" && len(room.Threads) == len(previousThreads) {
		saveErr = saveRoomThreadsForState(s.statePath, *room, operation)
		if saveErr == nil {
			saveErr = saveRoomMessagesForState(s.statePath, *room, operation)
		}
		if saveErr == nil {
			s.recordSessionStampLocked(room.ID)
		}
	} else {
		saveErr = s.saveMessageProjectionLocked(*room, false, operation)
	}
	if saveErr != nil {
		for i, update := range updates {
			room.Messages[update.index].Metadata = previousMetadata[i]
		}
		room.Threads = previousThreads
		return false, saveErr
	}
	for _, update := range updates {
		presented := s.presentMessageLocked(*room, room.Messages[update.index], "")
		s.publishMessageCreatedLocked(roomID, update.message.SenderID, presented, MessageUpdate)
	}
	return true, nil
}

// Reload refreshes external changes without losing live, coalesced progress.
// Only service startup interrupts saved turns; an HTTP history read is not a
// process restart. Compare revisions so a newer persisted terminal event wins.
func (s *Service) preserveTurnProgressLocked(state *Bootstrap) {
	for r := range state.Rooms {
		loaded := &state.Rooms[r]
		current := s.rooms[loaded.ID]
		if current == nil {
			continue
		}
		byID := make(map[string]int, len(loaded.Messages))
		for i, message := range loaded.Messages {
			byID[message.ID] = i
		}
		for _, message := range current.Messages {
			live := messageTurnProgress(message)
			if live == nil {
				continue
			}
			i, exists := byID[message.ID]
			if !exists {
				if live["status"] == "running" || live["status"] == "waiting" {
					loaded.Messages = append(loaded.Messages, cloneMessage(message))
				}
				continue
			}
			saved := messageTurnProgress(loaded.Messages[i])
			liveRevision, _ := live["revision"].(float64)
			savedRevision, _ := saved["revision"].(float64)
			if saved != nil && live["id"] == saved["id"] && liveRevision >= savedRevision {
				loaded.Messages[i] = cloneMessage(message)
			}
		}
	}
}

func messageTurnProgress(message Message) map[string]any {
	meta, _ := message.Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	return progress
}

// HasTurnReceipt checks the persisted source/recipient pair. Any prior
// admission, including an interrupted one, requires explicit continuation.
func (s *Service) HasTurnReceipt(roomID, source, sender string) bool {
	if sender == "" || source == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	sender = s.resolveUserIDLocked(sender)
	room := s.rooms[roomID]
	if room == nil {
		return false
	}
	for i := len(room.Messages) - 1; i >= 0; i-- {
		m := &room.Messages[i]
		if m.ID == source {
			break
		}
		if m.SenderID == sender && messageTurnProgress(*m) != nil && activitySourceID(*m) == source {
			return true
		}
	}
	return false
}
