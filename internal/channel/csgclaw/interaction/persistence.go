package interaction

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/channel"
	"csgclaw/internal/diagnostics"
)

type persistedRoute struct {
	Turn        channel.TurnContext        `json:"turn"`
	RequesterID string                     `json:"requester_id"`
	Snapshot    activity.UserInputSnapshot `json:"snapshot"`
	Pending     bool                       `json:"pending"`
}

func persistedSnapshot(snapshot activity.UserInputSnapshot) activity.UserInputSnapshot {
	snapshot = activity.PublicUserInputSnapshot(snapshot)
	for id, answer := range snapshot.Answers {
		if answer.Secret {
			answer.Text, answer.OptionLabel, answer.OptionIndex = "******", "", 0
			snapshot.Answers[id] = answer
		}
	}
	return snapshot
}

// ConfigurePersistence restores detached scheduled forms before serving requests.
func (c *Coordinator) ConfigurePersistence(path string) error {
	if c == nil || strings.TrimSpace(path) == "" {
		return fmt.Errorf("interaction persistence path is required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.storePath != "" {
		return fmt.Errorf("interaction persistence already configured")
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && len(data) == 0 {
		return fmt.Errorf("persisted interactions file is empty")
	}
	var entries map[string]persistedRoute
	if len(data) != 0 {
		if err := json.Unmarshal(data, &entries); err != nil {
			return fmt.Errorf("read persisted interactions: %w", err)
		}
	}
	for id, entry := range entries {
		if id == "" || id != entry.Snapshot.ID || entry.Turn.ScheduledSourceID == "" || entry.Turn.RoomID == "" || entry.Turn.AgentID == "" {
			return fmt.Errorf("invalid persisted interaction %q", id)
		}
		snapshot := persistedSnapshot(entry.Snapshot)
		c.routes[id] = route{turn: entry.Turn, requesterID: entry.RequesterID, detached: entry.Pending, restored: true, snapshot: &snapshot}
	}
	c.storePath = path
	return nil
}

func (c *Coordinator) saveRoutesLocked() error {
	if c.storePath == "" {
		return nil
	}
	entries := make(map[string]persistedRoute)
	for id, where := range c.routes {
		if where.snapshot != nil {
			entries[id] = persistedRoute{Turn: where.turn, RequesterID: where.requesterID, Snapshot: persistedSnapshot(*where.snapshot), Pending: where.detached}
		}
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	dir := filepath.Dir(c.storePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".interactions-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, c.storePath)
}

func (c *Coordinator) respondPersisted(ctx context.Context, req activity.UserInputResponseRequest) (bool, activity.UserInputSnapshot, error) {
	c.mu.Lock()
	where, ok := c.routes[req.ActivityID]
	if !ok || where.snapshot == nil {
		c.mu.Unlock()
		return false, activity.UserInputSnapshot{}, nil
	}
	snapshot := activity.PublicUserInputSnapshot(*where.snapshot)
	if req.Channel != string(channel.ChannelCSGClaw) || req.RoomID != where.turn.RoomID || strings.TrimSpace(req.ResponderID) == "" {
		c.mu.Unlock()
		return true, snapshot, activity.ErrUserInputNotFound
	}
	snapshot.Channel, snapshot.RoomID, snapshot.ThreadRootID, snapshot.RequesterID = string(channel.ChannelCSGClaw), where.turn.RoomID, where.turn.ThreadRootID, where.requesterID
	if snapshot.Status != activity.UserInputStatusPending {
		c.mu.Unlock()
		if snapshot.Status == activity.UserInputStatusCanceled || snapshot.Status == activity.UserInputStatusInterrupted || snapshot.Status == activity.UserInputStatusExpired {
			return true, snapshot, activity.ErrUserInputGone
		}
		return true, snapshot, activity.ErrUserInputAlreadyResolved
	}
	now := time.Now().UTC()
	if snapshot.AutoResolveAt != nil && !now.Before(*snapshot.AutoResolveAt) {
		c.mu.Unlock()
		return true, snapshot, activity.ErrUserInputGone
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return true, snapshot, err
	}
	status, _, answers, err := activity.BuildUserInputResponse(snapshot.Questions, req.Response)
	if err != nil {
		c.mu.Unlock()
		return true, snapshot, err
	}
	snapshot.Status, snapshot.Answers, snapshot.ResolvedAt, snapshot.ResponderID = status, answers, &now, req.ResponderID
	snapshot = persistedSnapshot(snapshot)
	if req.RecordTranscript != nil && len(req.Response.Answers) != 0 {
		if err := req.RecordTranscript(ctx, snapshot); err != nil {
			c.mu.Unlock()
			return true, snapshot, err
		}
	}
	previous := where
	where.snapshot = &snapshot
	where.detached = status == activity.UserInputStatusAnswered || status == activity.UserInputStatusSkipped
	where.submitting = where.detached
	c.routes[req.ActivityID] = where
	if err := c.saveRoutesLocked(); err != nil {
		c.routes[req.ActivityID] = previous
		c.mu.Unlock()
		return true, snapshot, err
	}
	c.mu.Unlock()
	// Keep the live Engine interaction and its rendered activity in sync. A
	// restarted Engine may no longer have this detached request; the durable
	// route remains authoritative in that case.
	resolution := agentengine.InteractionResolution{ConversationKey: where.turn.ConversationKey, InteractionID: req.ActivityID, ResponderID: req.ResponderID, Answers: make(map[string]agentengine.InteractionAnswer, len(req.Response.Answers))}
	for id, answer := range req.Response.Answers {
		resolution.Answers[id] = agentengine.InteractionAnswer{Values: append([]string(nil), answer.Answers...), Skipped: len(answer.Answers) == 0}
	}
	if conversation := c.engine.Conversations(where.turn.AgentID); conversation != nil {
		if err := conversation.Resolve(ctx, resolution); err != nil && agentengine.ErrorCodeOf(err) != agentengine.ErrorInteractionNotFound {
			slog.Warn("could not update live scheduled interaction", "interaction_id", req.ActivityID, "error", diagnostics.Redact(err.Error()))
		}
	}
	if where.submitting {
		go c.retryPersistedContinuation(req.ActivityID)
	}
	return true, snapshot, nil
}

// AcknowledgeContinuation clears an outbox item after a confirmed outcome or
// an idempotent rejection of an already-admitted continuation.
func (c *Coordinator) AcknowledgeContinuation(messageID string) error {
	if !strings.HasPrefix(messageID, "structured-user-input-") {
		return nil
	}
	id := strings.TrimPrefix(messageID, "structured-user-input-")
	c.mu.Lock()
	defer c.mu.Unlock()
	where, ok := c.routes[id]
	if !ok || where.snapshot == nil || !where.detached {
		return nil
	}
	previous := where
	where.detached, where.submitting = false, false
	c.routes[id] = where
	if err := c.saveRoutesLocked(); err != nil {
		previous.ackPending = true
		c.routes[id] = previous
		return err
	}
	return nil
}

func (c *Coordinator) retryPersistedContinuation(id string) {
	for {
		c.mu.Lock()
		where, ok := c.routes[id]
		submitter := c.submitter
		recoverWait := c.recoverScheduledWait
		c.mu.Unlock()
		if !ok || !where.detached || where.snapshot == nil || !where.submitting {
			return
		}
		if where.ackPending {
			if c.AcknowledgeContinuation("structured-user-input-"+id) == nil {
				return
			}
			if !c.waitRetry() {
				return
			}
			continue
		}
		prompt, err := activity.UserInputContinuationPrompt(*where.snapshot)
		if err != nil {
			return
		}
		turn := where.turn
		if where.restored {
			if recoverWait == nil {
				if !c.waitRetry() {
					return
				}
				continue
			}
			if err := recoverWait(turn.RoomID, turn.ScheduledSourceID, turn.AgentID, "structured-user-input-"+id); err != nil {
				if !c.waitRetry() {
					return
				}
				continue
			}
		}
		if submitter != nil {
			current, known := false, true
			if checker, ok := submitter.(interface {
				ContinuationStatus(channel.BindingID, agentengine.ConversationKey, string) (bool, bool, error)
			}); ok {
				var checkErr error
				current, known, checkErr = checker.ContinuationStatus(turn.BindingID, turn.ConversationKey, turn.SourceMessageID)
				if checkErr != nil {
					if !c.waitRetry() {
						return
					}
					continue
				}
			} else {
				current = submitter.IsCurrent(turn.BindingID, turn.ConversationKey, turn.SourceMessageID)
			}
			if !current && (known || !where.restored) {
				if !c.waitRetry() {
					return
				}
				continue
			}
			binding := channel.Binding{ID: string(turn.BindingID), Channel: channel.ChannelCSGClaw, ParticipantID: turn.ParticipantID, AgentID: turn.AgentID, Enabled: true}
			event := channel.Event{ScheduledSourceID: turn.ScheduledSourceID, TaskID: turn.TaskID, RoomManager: turn.RoomManager, TaskAttempt: turn.TaskAttempt, Channel: string(channel.ChannelCSGClaw), ParticipantID: turn.ParticipantID, MessageID: "structured-user-input-" + id, RoomID: turn.RoomID, Locale: turn.Locale, ChatType: turn.ChatType, Text: prompt, ThreadRootID: turn.ThreadRootID}
			_ = submitter.Submit(binding, event)
		}
		if !c.waitRetry() {
			return
		}
	}
}

func (c *Coordinator) waitRetry() bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-c.done:
		return false
	}
}
