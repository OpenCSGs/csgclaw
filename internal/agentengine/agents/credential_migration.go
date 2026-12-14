package agents

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"

	agentruntime "csgclaw/internal/runtime"
)

func newCredentialMigration(previous Agent) (*agentruntime.CredentialMigration, error) {
	dir := templateWorkspaceDirectory(previous.RuntimeOptions)
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("resolve previous credential directory: %w", err)
		}
		dir = abs
	}
	digests := make(map[string]string, len(previous.runtimeCredentials))
	for name, value := range previous.runtimeCredentials {
		sum := sha256.Sum256([]byte(value))
		digests[name] = hex.EncodeToString(sum[:])
	}
	return &agentruntime.CredentialMigration{
		ID: rand.Text(), WorkspaceDir: dir, FileDigests: digests,
	}, nil
}

// The caller holds the worker lifecycle lock. The target configuration and the
// cleanup intent must be durable before removing anything in the old workspace.
func (s *Controller) finishCredentialMigration(ctx context.Context, worker Agent) error {
	pending := worker.credentialMigration
	if pending == nil {
		return nil
	}
	rt, err := s.runtimeForKind(worker.RuntimeKind)
	if err != nil {
		return err
	}
	cleaner, ok := rt.(agentruntime.CredentialMigrationCleaner)
	if !ok {
		return fmt.Errorf("runtime %q cannot finish credential migration", worker.RuntimeKind)
	}
	remaining, cleanupErr := cleaner.CleanupMigratedCredentials(ctx, worker.ID, *pending)
	if len(remaining) == len(pending.FileDigests) {
		return cleanupErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, key, found := s.agentByIDLocked(worker.ID)
	if !found {
		return fmt.Errorf("agent %q not found", worker.ID)
	}
	before := current
	current.credentialMigration = nil
	if len(remaining) > 0 {
		next := *pending
		next.FileDigests = remaining
		current.credentialMigration = &next
	}
	s.putAgentLocked(key, current)
	if err := s.saveLocked(); err != nil {
		s.putAgentLocked(key, before)
		return errors.Join(cleanupErr, err)
	}
	return cleanupErr
}
