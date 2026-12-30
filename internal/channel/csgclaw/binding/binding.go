package binding

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/channel/csgclaw/ingress"
)

const workerCloseTimeout = 5 * time.Second

// Manager owns Binding-scoped ingress workers. Agent Start/Stop/Recreate must
// not call Ensure or Stop; only Binding create/update/delete should.
type Manager struct {
	adapter *execution.Adapter
	options []ingress.WorkerOption

	mu      sync.Mutex
	workers map[channel.BindingID]*ingress.Worker
}

func NewManager(adapter *execution.Adapter, options ...ingress.WorkerOption) (*Manager, error) {
	if adapter == nil {
		return nil, fmt.Errorf("built-in IM adapter is required")
	}
	return &Manager{adapter: adapter, options: append([]ingress.WorkerOption(nil), options...), workers: make(map[channel.BindingID]*ingress.Worker)}, nil
}

func (m *Manager) Ensure(value channel.Binding) error {
	if m == nil || m.adapter == nil {
		return fmt.Errorf("built-in IM worker manager is not configured")
	}
	bindingID := value.StableID()
	if bindingID == "" || strings.TrimSpace(value.AgentID) == "" {
		return fmt.Errorf("binding id and agent id are required")
	}
	normalized := channel.Binding{
		ID:            string(bindingID),
		Channel:       channel.ChannelCSGClaw,
		ParticipantID: strings.TrimSpace(value.ParticipantID),
		AgentID:       strings.TrimSpace(value.AgentID),
		Enabled:       true,
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if existing := m.workers[bindingID]; existing != nil {
		if existing.SameBinding(normalized) {
			return nil
		}
		delete(m.workers, bindingID)
		if err := closeWorker(existing); err != nil {
			return fmt.Errorf("replace built-in IM binding %q: %w", bindingID, err)
		}
	}
	worker, err := ingress.NewWorker(m.adapter, normalized, m.options...)
	if err != nil {
		return err
	}
	m.workers[bindingID] = worker
	return nil
}

func (m *Manager) Stop(bindingID channel.BindingID) {
	if m == nil {
		return
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	delete(m.workers, bindingID)
	m.mu.Unlock()
	if worker != nil {
		if err := closeWorker(worker); err != nil {
			slog.Warn("stop built-in IM binding failed", "binding_id", bindingID, "error", err)
		}
	}
}

func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	workers := make([]*ingress.Worker, 0, len(m.workers))
	for id, worker := range m.workers {
		workers = append(workers, worker)
		delete(m.workers, id)
	}
	m.mu.Unlock()
	for _, worker := range workers {
		if err := closeWorker(worker); err != nil {
			slog.Warn("close built-in IM binding failed", "error", err)
		}
	}
}

// Submit enqueues an already-routed source event onto the binding worker.
func (m *Manager) Submit(value channel.Binding, event channel.Event) error {
	if m == nil {
		return fmt.Errorf("built-in IM worker manager is not configured")
	}
	bindingID := value.StableID()
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return fmt.Errorf("binding worker %q is not running", bindingID)
	}
	return worker.Submit(event)
}

// Steer inserts text into the running turn for this binding. It never enqueues
// a new turn; the returned channel reports whether the runtime accepted it.
func (m *Manager) Steer(value channel.Binding, event channel.Event) (<-chan error, error) {
	if m == nil {
		return nil, fmt.Errorf("built-in IM worker manager is not configured")
	}
	bindingID := value.StableID()
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return nil, fmt.Errorf("binding worker %q is not running", bindingID)
	}
	return worker.Steer(event)
}

// Snapshot returns the binding's waiting source events in acceptance order.
func (m *Manager) Snapshot(ctx context.Context, bindingID channel.BindingID, roomID, threadRootID string) ([]channel.QueueItem, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: built-in IM worker manager is not configured", channel.ErrQueueUnavailable)
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return nil, fmt.Errorf("%w: binding worker %q is not running", channel.ErrQueueUnavailable, bindingID)
	}
	return worker.Snapshot(ctx, roomID, threadRootID), nil
}

// Reserve holds one waiting source event while the caller deletes its room
// message. A reservation must be committed or cancelled.
func (m *Manager) Reserve(ctx context.Context, bindingID channel.BindingID, roomID, threadRootID, messageID string) (channel.QueueItem, error) {
	if m == nil {
		return channel.QueueItem{}, fmt.Errorf("%w: built-in IM worker manager is not configured", channel.ErrQueueUnavailable)
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return channel.QueueItem{}, fmt.Errorf("%w: binding worker %q is not running", channel.ErrQueueUnavailable, bindingID)
	}
	return worker.Reserve(ctx, messageID, roomID, threadRootID)
}

func (m *Manager) CommitWithdraw(ctx context.Context, bindingID channel.BindingID, messageID, outcome string) error {
	if m == nil {
		return fmt.Errorf("%w: built-in IM worker manager is not configured", channel.ErrQueueUnavailable)
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return fmt.Errorf("%w: binding worker %q is not running", channel.ErrQueueUnavailable, bindingID)
	}
	return worker.CommitWithdraw(ctx, messageID, outcome)
}

func (m *Manager) CancelWithdraw(ctx context.Context, bindingID channel.BindingID, messageID string) error {
	if m == nil {
		return fmt.Errorf("%w: built-in IM worker manager is not configured", channel.ErrQueueUnavailable)
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return fmt.Errorf("%w: binding worker %q is not running", channel.ErrQueueUnavailable, bindingID)
	}
	return worker.CancelWithdraw(ctx, messageID)
}

func (m *Manager) Promote(ctx context.Context, bindingID channel.BindingID, messageID string) error {
	if m == nil {
		return fmt.Errorf("%w: built-in IM worker manager is not configured", channel.ErrQueueUnavailable)
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	if worker == nil {
		return fmt.Errorf("%w: binding worker %q is not running", channel.ErrQueueUnavailable, bindingID)
	}
	return worker.Promote(ctx, messageID)
}

// IsCurrent checks detached continuation freshness without changing the
// Binding worker lifecycle.
func (m *Manager) IsCurrent(bindingID channel.BindingID, key agentengine.ConversationKey, sourceMessageID string) bool {
	if m == nil {
		return false
	}
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	m.mu.Lock()
	worker := m.workers[bindingID]
	m.mu.Unlock()
	return worker != nil && worker.IsCurrent(key, sourceMessageID)
}

// ContinuationCurrent distinguishes an unavailable worker from a superseded
// turn so a transient worker restart does not discard an answer.
func (m *Manager) ContinuationCurrent(bindingID channel.BindingID, key agentengine.ConversationKey, sourceMessageID string) (bool, error) {
	if m == nil {
		return false, fmt.Errorf("built-in IM worker manager is not configured")
	}
	m.mu.Lock()
	worker := m.workers[channel.BindingID(strings.TrimSpace(string(bindingID)))]
	m.mu.Unlock()
	if worker == nil {
		return false, fmt.Errorf("binding worker is not running")
	}
	return worker.IsCurrent(key, sourceMessageID), nil
}

func (m *Manager) ContinuationStatus(bindingID channel.BindingID, key agentengine.ConversationKey, sourceMessageID string) (bool, bool, error) {
	if m == nil {
		return false, false, fmt.Errorf("built-in IM worker manager is not configured")
	}
	m.mu.Lock()
	worker := m.workers[channel.BindingID(strings.TrimSpace(string(bindingID)))]
	m.mu.Unlock()
	if worker == nil {
		return false, false, fmt.Errorf("binding worker is not running")
	}
	current, known := worker.ContinuationStatus(key, sourceMessageID)
	return current, known, nil
}

func closeWorker(worker *ingress.Worker) error {
	if worker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerCloseTimeout)
	defer cancel()
	return worker.Close(ctx)
}
