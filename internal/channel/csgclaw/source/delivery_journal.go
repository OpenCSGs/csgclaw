package source

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"csgclaw/internal/im"
)

// deliveryJournal keeps one small file with the source events that were handed
// to a worker but have not reached a terminal state yet. It exists for one
// reason: when the process dies mid-turn, the event lived only in memory and
// the user saw a message disappear without a reply. On the next start the
// journal is drained and each entry is reported in its room instead of being
// silently dropped. Entries are intentionally not re-executed: re-running a
// turn the user may already have paid for is worse than asking them to resend.
const maxDeliveryJournalEntries = 128

type journalEntry struct {
	ParticipantID string `json:"participant_id"`
	// RecipientUserID is captured when the event is handed over, while the
	// participant table is definitely loaded. Recovery runs at startup and
	// may look the participant up before the table is hydrated; storing the
	// id here keeps the notice from being skipped in exactly that window.
	RecipientUserID string              `json:"recipient_user_id,omitempty"`
	Event           im.ParticipantEvent `json:"event"`
}

type deliveryJournal struct {
	mu     sync.Mutex
	path   string
	order  []string
	events map[string]journalEntry
}

func newDeliveryJournal(path string) *deliveryJournal {
	return &deliveryJournal{path: path, events: make(map[string]journalEntry)}
}

// load reads a journal written by a previous process and returns its entries.
// A missing file is normal; a corrupt one is reported once and dropped.
func (j *deliveryJournal) load() []journalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	data, err := os.ReadFile(j.path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("delivery journal unreadable", "path", j.path, "error", err)
		}
		return nil
	}
	var entries []journalEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		slog.Warn("delivery journal corrupt; dropping", "path", j.path, "error", err)
		return nil
	}
	_ = os.Remove(j.path)
	return entries
}

func (j *deliveryJournal) track(participantID, recipientUserID string, event im.ParticipantEvent) {
	if j == nil || j.path == "" || event.MessageID == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.events[event.MessageID]; !ok {
		j.order = append(j.order, event.MessageID)
	}
	j.events[event.MessageID] = journalEntry{ParticipantID: participantID, RecipientUserID: recipientUserID, Event: event}
	for len(j.order) > maxDeliveryJournalEntries {
		oldest := j.order[0]
		j.order = j.order[1:]
		delete(j.events, oldest)
	}
	j.flushLocked()
}

func (j *deliveryJournal) clear(messageID string) {
	if j == nil || j.path == "" || messageID == "" {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.events[messageID]; !ok {
		return
	}
	delete(j.events, messageID)
	for i, id := range j.order {
		if id == messageID {
			j.order = append(j.order[:i], j.order[i+1:]...)
			break
		}
	}
	j.flushLocked()
}

func (j *deliveryJournal) flushLocked() {
	entries := make([]journalEntry, 0, len(j.order))
	for _, id := range j.order {
		if entry, ok := j.events[id]; ok {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		// Nothing in flight: drop the file instead of leaving a "[]" husk.
		if err := os.Remove(j.path); err != nil && !os.IsNotExist(err) {
			slog.Warn("delivery journal cleanup failed", "path", j.path, "error", err)
		}
		return
	}
	data, err := json.Marshal(entries)
	if err != nil {
		slog.Warn("delivery journal encode failed", "error", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o755); err != nil {
		slog.Warn("delivery journal dir failed", "path", j.path, "error", err)
		return
	}
	tmp := fmt.Sprintf("%s.tmp-%d", j.path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		slog.Warn("delivery journal write failed", "path", tmp, "error", err)
		return
	}
	if err := os.Rename(tmp, j.path); err != nil {
		slog.Warn("delivery journal replace failed", "path", j.path, "error", err)
		_ = os.Remove(tmp)
	}
}

