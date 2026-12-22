package codex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"csgclaw/internal/runtime/conversationconfig"
	"github.com/google/uuid"
)

// The Agent-local index makes removal proportional to that Agent's own
// history. A copy of a local receipt alone never grants access to a thread.
func receiptPath(l *liveSession, id string) (string, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return "", fmt.Errorf("invalid native thread ID")
	}
	return filepath.Join(l.spec.RuntimeDir, "shared-threads", id), nil
}

// checkOwner protects inactive threads too, including after a restart.
// Only a native thread/start result or an Agent-local rollout can claim an ID.
func (s *sharedServer) checkOwner(agentID, id string, claim bool) error {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	path := filepath.Join(s.home, "owners", id)
	owner, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && claim {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		return conversationconfig.WriteAtomic(path, []byte(agentID))
	}
	if err != nil {
		return fmt.Errorf("read Codex thread owner: %w", err)
	}
	if string(owner) != agentID {
		return errors.New("Codex thread belongs to another Agent")
	}
	return nil
}

func markSharedThread(l *liveSession, id string) error {
	path, err := receiptPath(l, id)
	if err != nil {
		return err
	}
	if err := l.shared.server.checkOwner(l.spec.AgentID, id, true); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) && isRegular(path) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// Import on the first access to a bound pre-upgrade thread. Never scan Agent
// histories during startup, rewrite the original, or copy a live SQLite DB.
func (p *sharedProcess) restore(ctx context.Context, l *liveSession, id string) error {
	marker, err := receiptPath(l, id)
	if err != nil {
		return err
	}
	if isRegular(marker) {
		return p.server.checkOwner(l.spec.AgentID, id, false)
	}
	l.migrationMu.Lock()
	defer l.migrationMu.Unlock()
	if isRegular(marker) {
		return p.server.checkOwner(l.spec.AgentID, id, false)
	}
	root, err := os.OpenRoot(l.spec.CodexHomeDir)
	if err != nil {
		return err
	}
	defer root.Close()
	rel, err := legacyRollout(ctx, root, id)
	if err != nil {
		return err
	}
	if rel == "" {
		// A thread created but never used may have no rollout.
		return appServerRPCError{Code: appServerRPCInvalidRequest, Message: "no rollout found for thread id " + id}
	}
	src, err := root.Open(rel)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("invalid legacy rollout")
	}
	if err := p.server.checkOwner(l.spec.AgentID, id, true); err != nil {
		return err
	}
	dst := filepath.Join(p.server.home, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		if !isRegular(dst) {
			return errors.New("invalid shared rollout")
		}
		return markSharedThread(l, id)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(dst), ".import-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = io.Copy(temp, src)
	if err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close(), ctx.Err()); err != nil {
		return err
	}
	if err = os.Rename(temp.Name(), dst); err != nil {
		return err
	}
	return markSharedThread(l, id)
}

func legacyRollout(ctx context.Context, root *os.Root, id string) (string, error) {
	match := func(name string) bool {
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, "-"+id+".jsonl")
	}
	// Codex UUIDv7 timestamps identify a day, including across time-zone moves.
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", err
	}
	if parsed.Version() == 7 {
		seconds, nanos := parsed.Time().UnixTime()
		day := time.Unix(seconds, nanos).UTC()
		for _, offset := range []int{0, -1, 1} {
			dir := "sessions/" + day.AddDate(0, 0, offset).Format("2006/01/02")
			entries, err := fs.ReadDir(root.FS(), dir)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			for _, entry := range entries {
				if entry.Type().IsRegular() && match(entry.Name()) {
					return filepath.Join(dir, entry.Name()), nil
				}
			}
		}
	}
	// Legacy UUIDs and imported sessions need a filename lookup only on first use.
	var found string
	err = fs.WalkDir(root.FS(), "sessions", func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == "sessions" && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.Type().IsRegular() && match(d.Name()) {
			found = filepath.FromSlash(path)
			return fs.SkipAll
		}
		return nil
	})
	return found, err
}

// DeleteAgentHistory runs only for permanent removal/replacement. Runtime
// recreation and service upgrades must preserve the Agent's bindings.
func (r *Runtime) DeleteAgentHistory(ctx context.Context, agentID string) error {
	if r.deps.SharedHome == "" {
		return nil
	}
	runtimeDir, err := r.runtimeDirForAgent(agentID)
	if err != nil {
		return err
	}
	dir := filepath.Join(runtimeDir, "shared-threads")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) || err == nil && len(entries) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	m, ok := r.sessionManager().(*appServerManager)
	if !ok || m.shared == nil {
		return errors.New("shared Codex runtime unavailable")
	}
	binary, err := r.ensureBinary(ctx)
	if err != nil {
		return err
	}
	s := m.shared
	s.mu.Lock()
	err = s.ensureLocked(ctx, binary)
	p := s.current
	s.mu.Unlock()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id || !entry.Type().IsRegular() {
			return errors.New("invalid Codex thread receipt")
		}
		if err := s.checkOwner(canonicalRuntimeAgentID(agentID), id, false); err != nil {
			return err
		}
		p.mu.RLock()
		current := p.owners[id]
		p.mu.RUnlock()
		if current != nil {
			return errors.New("cannot delete a thread owned by a live Codex session")
		}
		if _, err := p.host.appClient.request(ctx, "thread/delete", map[string]string{"threadId": id}); err != nil && !missingSavedThread(err, id) {
			return fmt.Errorf("delete native history for %s: %w", id, err)
		}
		if err := os.Remove(filepath.Join(dir, id)); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(s.home, "owners", id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
