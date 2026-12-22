package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
)

// sharedServer owns one transport per CSGClaw runtime. Its lock serializes
// generation changes, never normal requests or event delivery.
type sharedServer struct {
	ownerMu                  sync.Mutex
	statusMu                 sync.Mutex
	status                   AppServerStatus
	manager                  *appServerManager
	home                     string
	callbackURL              string // host-only proxy exclusion, never an Agent environment
	mu                       sync.Mutex
	current                  *sharedProcess
	pending                  map[string]SessionSpec // failed logical restores, protected by mu
	closed                   bool
	incompatible             error
	failures                 int
	nextStart                time.Time
	timer                    *time.Timer
	probeEvery, probeTimeout time.Duration
}

type sharedProcess struct {
	server    *sharedServer
	transport *appServerManager
	host      *liveSession
	mu        sync.RWMutex
	owners    map[string]*liveSession
}

func newSharedServer(m *appServerManager, home string) *sharedServer {
	return &sharedServer{status: AppServerStatus{State: "idle"}, manager: m, home: home, probeEvery: 15 * time.Second, probeTimeout: 5 * time.Second}
}

func (s *sharedServer) start(ctx context.Context, spec SessionSpec) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("Codex runtime closed")
	}
	if s.callbackURL == "" {
		s.callbackURL = spec.Profile.Env["CSGCLAW_BASE_URL"]
	}
	if err := s.ensureLocked(ctx, spec.BinaryPath); err != nil {
		return nil, err
	}
	if current := s.manager.liveSession(spec.RuntimeID); current != nil {
		if current.spec.AgentID != spec.AgentID {
			return nil, errors.New("Codex runtime belongs to another Agent")
		}
		return current.snapshot(), nil
	}
	session, err := s.attachLocked(spec)
	if err == nil {
		s.clearPendingLocked(spec.RuntimeID)
	}
	return session, err
}

func (s *sharedServer) attachLocked(spec SessionSpec) (*Session, error) {
	p := s.current
	saved, err := s.manager.savedSession(spec.RuntimeDir)
	if err != nil {
		return nil, fmt.Errorf("read saved Codex session: %w", err)
	}
	env, digests, err := buildSessionEnvironment(spec)
	if err != nil {
		return nil, err
	}
	live := newLiveSession(spec, p.host.appClient)
	live.shared = p
	live.lifetime, live.retire = context.WithCancel(context.Background())
	live.shellEnv = agentShellEnvironment(spec, env)
	live.serverInfo = p.host.serverInfo
	live.telemetry = p.host.telemetry
	live.cmd = p.host.cmd
	session := startedSession(spec, saved, digests, p.host.cmd.Process.Pid)
	session.Shared = true
	live.session = session
	// Never include another Agent's stderr in an exported turn diagnostic.
	live.diagnosticObserver = diagnostics.NewRuntimeObserver(spec.StderrPath, spec.RuntimeID, session.ProcessID, 0, nil)
	m := s.manager
	m.mu.Lock()
	m.sessions[spec.RuntimeID] = live
	m.mu.Unlock()
	return live.snapshot(), nil
}

// No Agent profile, credentials or workspace belongs to the child process.
// All per-Agent state is projected on thread/start and cold thread/resume.
func (s *sharedServer) ensureLocked(ctx context.Context, binary string) error {
	if s.incompatible != nil {
		return s.incompatible
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed {
		return errors.New("Codex runtime closed")
	}
	if p := s.current; p != nil {
		select {
		case <-p.host.done:
			s.exitedLocked(p)
		default:
			// A failed write can close the transport before the process exits.
			// Let the supervisor recover it without attaching another session.
			if !p.host.appClient.openForTurns() {
				return errors.New("Codex app-server transport closed")
			}
			return nil
		}
	}
	if remaining := time.Until(s.nextStart); remaining > 0 {
		return fmt.Errorf("Codex app-server restarting, retry in %s", remaining.Round(time.Millisecond))
	}
	s.setState("starting", nil)
	if err := os.MkdirAll(s.home, 0700); err != nil {
		s.retryLocked(binary)
		return err
	}
	m := s.manager
	p := &sharedProcess{server: s, owners: make(map[string]*liveSession)}
	p.transport = newAppServerManager(managerDeps{OpenFile: m.deps.OpenFile, ReadFile: m.deps.ReadFile})
	p.transport.router = p
	spec := SessionSpec{RuntimeID: "shared-codex", BinaryPath: binary, WorkspaceDir: s.home, HomeDir: s.home, CodexHomeDir: s.home, StderrPath: filepath.Join(s.home, stderrLogFileName)}
	// A request deadline or the deletion of an Agent must not own the
	// lifetime or diagnostics of the physical server.
	_, err := p.transport.Start(context.Background(), spec)
	if err != nil {
		s.retryLocked(binary)
		return err
	}
	p.host = p.transport.liveSession(spec.RuntimeID)
	if p.host == nil {
		s.retryLocked(binary)
		return errors.New("Codex exited during initialization")
	}
	// The previous desktop bundle accepts thread/start with per-thread
	// providers but rejects turn/start against the process default. Detect
	// that incompatible bundle before publishing ready or consuming a turn.
	if version := codexServerVersion(p.host.serverInfo); version == "0.167.1" {
		s.incompatible = fmt.Errorf("Codex %s cannot use per-agent providers on a shared server; reinstall the bundled Codex runtime and restart CSGClaw", version)
		s.statusMu.Lock()
		s.status.State = "incompatible"
		s.status.Version = version
		s.status.PID = 0
		s.status.NextRestart = nil
		s.statusMu.Unlock()
		return errors.Join(s.incompatible, p.transport.Close())
	}
	s.current = p
	s.setState("recovering", p)
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	// Reattach logical sessions without loading a single rollout or replaying
	// a turn. Their next request resumes the current persisted thread ID.
	m.mu.RLock()
	old := make([]*liveSession, 0, len(m.sessions))
	for _, l := range m.sessions {
		old = append(old, l)
	}
	m.mu.RUnlock()
	recovered := 0
	for _, l := range old {
		cfg := l.spec
		meta := l.currentMetadata()
		cfg.ConversationSessions = meta.ConversationSessions
		cfg.FilePublishingConversations = meta.FilePublishingConversations
		if _, err := s.attachLocked(cfg); err != nil {
			m.detachSession(cfg.RuntimeID, l)
			if s.pending == nil {
				s.pending = make(map[string]SessionSpec)
			}
			s.pending[cfg.RuntimeID] = cfg
			slog.Error("Codex Agent recovery failed", "runtime_id", cfg.RuntimeID, "error", err)
			continue
		}
		recovered++
	}
	s.setState("ready", p)
	slog.Info("shared Codex app-server recovery finished", "pid", p.host.cmd.Process.Pid, "recovered_agents", recovered, "pending_agents", len(s.pending), "consecutive_failures", s.failures)
	go p.watch()
	return nil
}

// Retry only local session attachment. Never replay model requests or tools.
// A busy lifecycle operation takes precedence over a background recovery.
func (s *sharedServer) retryPending(p *sharedProcess) {
	if !s.mu.TryLock() {
		return
	}
	defer s.mu.Unlock()
	if s.closed || s.current != p {
		return
	}
	for id, spec := range s.pending {
		if _, err := s.attachLocked(spec); err == nil {
			s.clearPendingLocked(id)
			slog.Info("Codex Agent recovered", "runtime_id", id)
		}
	}
}
func (s *sharedServer) clearPendingLocked(id string) bool {
	if _, ok := s.pending[id]; !ok {
		return false
	}
	delete(s.pending, id)
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	h := &s.status
	h.PendingAgents = len(s.pending)
	if h.PendingAgents == 0 && h.State == "degraded" && h.MissedHeartbeats == 0 {
		h.State = "ready"
	}
	return true
}

func (s *sharedServer) retryLocked(binary string) {
	if s.closed {
		return
	}
	s.failures++
	delay := time.Second << min(s.failures-1, 5)
	s.nextStart = time.Now().UTC().Add(delay)
	s.setState("restarting", nil)
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.current != nil {
			return
		}
		if err := s.ensureLocked(context.Background(), binary); err != nil {
			slog.Error("shared Codex restart failed", "error", err)
		}
	})
	slog.Warn("shared Codex restart scheduled", "consecutive_failures", s.failures, "backoff", delay)
}

func (s *sharedServer) exitedLocked(p *sharedProcess) {
	if s.current != p {
		return
	}
	s.current = nil
	s.setState("exited", p)
	m := s.manager
	m.mu.RLock()
	var detached []*liveSession
	for _, live := range m.sessions {
		if live.shared == p {
			detached = append(detached, live)
		}
	}
	m.mu.RUnlock()
	for _, live := range detached {
		if s.closed {
			m.detachSession(live.spec.RuntimeID, live)
		}
		live.exitFailure = p.host.exitFailure
		live.diagnosticObserver.ExitWithDetails(p.host.cmd.ProcessState.ExitCode(), live.exitFailure, p.host.stopErr, live.exitFailure.RuntimeExit)
		live.closeRoutes()
		close(live.done)
		live.retire()
		s.cancelInteractions(live)
	}
	if s.closed {
		return
	}
	if time.Since(p.host.session.StartedAt) > time.Minute {
		s.failures = 0
	}
	slog.Error("shared Codex app-server exited", "pid", p.host.cmd.Process.Pid, "affected_agents", len(detached), "cause", p.host.exitFailure)
	s.retryLocked(p.host.spec.BinaryPath)
}

func (p *sharedProcess) watch() {
	s := p.server
	ticker := time.NewTicker(s.probeEvery)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-p.host.done:
			s.mu.Lock()
			s.exitedLocked(p)
			s.mu.Unlock()
			return
		case <-ticker.C:
			// A pipe write may itself block on a wedged process. Bound the entire
			// round trip and count consecutive timeouts, not model generation time.
			ctx, cancel := context.WithTimeout(context.Background(), s.probeTimeout)
			response := make(chan error, 1)
			go func() {
				_, err := p.host.appClient.request(ctx, "thread/loaded/list", map[string]any{"limit": 1})
				response <- err
			}()
			var err error
			select {
			case err = <-response:
			case <-ctx.Done():
				err = ctx.Err()
			case <-p.host.done:
				cancel()
				continue
			}
			cancel()
			var remoteError appServerRPCError
			if err == nil || errors.As(err, &remoteError) {
				misses = 0
				p.heartbeat(0)
				s.retryPending(p)
				continue
			}
			misses++
			p.heartbeat(misses)
			slog.Warn("shared Codex RPC heartbeat missed", "pid", p.host.cmd.Process.Pid, "misses", misses)
			if misses >= 3 {
				p.host.markStopping("heartbeat_timeout")
				if err := p.host.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					slog.Error("terminate unresponsive Codex", "error", err)
				}
			}
		}
	}
}

func (s *sharedServer) cancelInteractions(l *liveSession) {
	id := l.spec.RuntimeID
	if b := s.manager.deps.Permission; b != nil {
		b.CancelSession(id, "")
	}
	if b := s.manager.deps.UserInput; b != nil {
		b.CancelSession(id, "")
	}
}

func (s *sharedServer) stop(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.manager
	m.mu.RLock()
	live := m.sessions[id]
	m.mu.RUnlock()
	if live == nil {
		if s.clearPendingLocked(id) {
			return nil
		}
		return os.ErrNotExist
	}
	live.retire()
	live.closeRoutes()
	s.cancelInteractions(live)
	p := live.shared
	select {
	case <-live.done:
		m.detachSession(id, live)
		return nil
	default:
	}
	// A turn may still be between sending turn/start and receiving its ID.
	// Let its normal cancellation path interrupt exactly that turn.
	live.calls.Lock()
	defer live.calls.Unlock()
	p.mu.Lock()
	var ids []string
	for tid, owner := range p.owners {
		if owner == live {
			ids = append(ids, tid)
			delete(p.owners, tid)
		}
	}
	p.mu.Unlock()
	m.detachSession(id, live)
	live.exitFailure = &contract.TurnError{Code: contract.ErrorRuntimeInterrupted, Message: "Agent stopped"}
	close(live.done)
	ctx, cancel := context.WithTimeout(ctx, appServerTurnInterruptTimeout)
	defer cancel()
	var result error
	for _, tid := range ids {
		if _, err := p.host.appClient.request(ctx, "thread/unsubscribe", map[string]string{"threadId": tid}); err != nil {
			result = errors.Join(result, fmt.Errorf("unsubscribe Codex thread %s: %w", tid, err))
		}
	}
	return result
}

func (s *sharedServer) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	clear(s.pending)
	defer s.setState("stopped", nil)
	if s.timer != nil {
		s.timer.Stop()
	}
	p := s.current
	if p == nil {
		s.manager.mu.Lock()
		clear(s.manager.sessions)
		s.manager.mu.Unlock()
		return nil
	}
	err := p.transport.Close()
	select {
	case <-p.host.done:
		s.exitedLocked(p)
	default:
	}
	return err
}

// A canceled thread/start or thread/resume can still succeed in Codex.
// Never unsubscribe a thread that is now owned by another live call.
func (p *sharedProcess) unsubscribeUnbound(id string) {
	p.mu.RLock()
	owner := p.owners[id]
	p.mu.RUnlock()
	if owner != nil || id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), appServerTurnInterruptTimeout)
	defer cancel()
	if _, err := p.host.appClient.request(ctx, "thread/unsubscribe", map[string]string{"threadId": id}); err != nil {
		slog.Warn("failed to release unbound Codex thread", "thread_id", id, "error", err)
	}
}

func (p *sharedProcess) bind(id string, l *liveSession) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.host.done:
		return errors.New("Codex generation exited")
	default:
	}
	if id == "" || l.lifetime.Err() != nil {
		return errors.New("cannot bind thread to an inactive Codex session")
	}
	if old := p.owners[id]; old != nil && old != l {
		return errors.New("Codex thread already belongs to another Agent")
	}
	p.owners[id] = l
	return nil
}
func (p *sharedProcess) owns(id string, l *liveSession) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.owners[id] == l
}
func (p *sharedProcess) owner(raw json.RawMessage) *liveSession {
	var payload struct {
		ThreadID string `json:"threadId"`
		Thread   struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.owners[firstNonEmpty(payload.ThreadID, payload.Thread.ID)]
}
func (p *sharedProcess) notify(note appServerNotification) {
	if l := p.owner(note.Params); l != nil {
		p.server.manager.handleAppServerNotification(l.spec.RuntimeID, l, note)
	}
}
func (p *sharedProcess) callback(req appServerServerRequest) (any, error) {
	l := p.owner(req.Params)
	if l == nil || l.lifetime.Err() != nil {
		return nil, errors.New("Codex callback has no active Agent owner")
	}
	return p.server.manager.handleAppServerServerRequest(l.spec.RuntimeID, l, req)
}
