package codex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	agentruntime "csgclaw/internal/runtime"
)

func privateCredentialDir(agentHome string) string {
	return filepath.Join(agentHome, hostStateDirName, "runtime-credentials")
}

// CleanupMigratedCredentials is called only after the private provisioning
// configuration has been committed. Its input is immutable across retries.
func (r *Runtime) CleanupMigratedCredentials(ctx context.Context, agentID string, migration agentruntime.CredentialMigration) (map[string]string, error) {
	remaining := maps.Clone(migration.FileDigests)
	home, err := r.deps.AgentHome(canonicalRuntimeAgentID(agentID))
	if err != nil {
		return remaining, err
	}
	oldDir := migration.WorkspaceDir
	if oldDir == "" {
		oldDir = r.Layout(home).WorkspaceRoot
	}
	oldDir, err = filepath.EvalSymlinks(oldDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return remaining, fmt.Errorf("resolve previous credential directory: %w", err)
	}
	root, err := os.OpenRoot(oldDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return remaining, fmt.Errorf("open previous credential directory: %w", err)
	}
	defer root.Close()
	private, err := filepath.EvalSymlinks(privateCredentialDir(home))
	if err != nil {
		return remaining, err
	}
	var cleanupErrors []error
	for _, key := range slices.Sorted(maps.Keys(remaining)) {
		if err := ctx.Err(); err != nil {
			cleanupErrors = append(cleanupErrors, err)
			break
		}
		name, err := normalizeCredentialPath(key)
		if err == nil {
			err = cleanMigratedFile(ctx, root, private, name, remaining[key], migration.ID)
		}
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("clean migrated credential %q: %w", key, err))
			continue
		}
		delete(remaining, key)
	}
	return remaining, errors.Join(cleanupErrors...)
}

func cleanMigratedFile(ctx context.Context, root *os.Root, private, name, digest, id string) error {
	parent := filepath.Dir(name)
	parentPath := filepath.Join(root.Name(), parent)
	realParent, err := filepath.EvalSymlinks(parentPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// A replaced parent may now point to someone else's files.
	if rel, err := filepath.Rel(parentPath, realParent); err != nil || rel != "." {
		slog.WarnContext(ctx, "Retained legacy credential under a symbolic link", "path", name)
		return nil
	}
	// An explicit legacy workspace can alias or contain the private directory.
	if rel, err := filepath.Rel(private, realParent); err == nil && filepath.IsLocal(rel) {
		return nil
	}
	dir, err := root.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	base := filepath.Base(name)
	staged := stagedCredentialName(id, base)
	if _, err := dir.Lstat(staged); errors.Is(err, os.ErrNotExist) {
		match, err := credentialMatches(dir, base, digest)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !match {
			slog.WarnContext(ctx, "Retained modified legacy credential", "path", name)
			return nil
		}
		if err := dir.Rename(base, staged); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// Recheck the file actually renamed. A concurrent edit or replacement
	// must survive, including if a crash occurred immediately after rename.
	match, err := credentialMatches(dir, staged, digest)
	if err != nil {
		return err
	}
	if !match {
		if err := dir.Link(staged, base); errors.Is(err, os.ErrExist) {
			original, statErr := dir.Lstat(base)
			backup, backupErr := dir.Lstat(staged)
			if err := errors.Join(statErr, backupErr); err != nil {
				return err
			}
			if !os.SameFile(original, backup) {
				slog.WarnContext(ctx, "Retained both versions of a modified legacy credential", "path", name, "backup", filepath.Join(realParent, staged))
				return nil
			}
		} else if err != nil {
			return fmt.Errorf("modified file preserved at %s: %w", filepath.Join(realParent, staged), err)
		}
		slog.WarnContext(ctx, "Restored modified legacy credential", "path", name)
	}
	return dir.Remove(staged)
}

func stagedCredentialName(id, base string) string {
	sum := sha256.Sum256([]byte(id + "/" + base))
	return fmt.Sprintf(".csgclaw-credential-%x", sum[:16])
}

func credentialMatches(root *os.Root, name, digest string) (bool, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	file, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil || !os.SameFile(current, info) {
		return false, err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), digest), nil
}
