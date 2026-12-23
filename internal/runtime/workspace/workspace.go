package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"csgclaw/internal/skill/installstate"
	templateembed "csgclaw/internal/template/embed"
)

var (
	errWorkspaceEmpty         = errors.New("workspace must contain at least one file")
	errWorkspacePathUnsafe    = errors.New("workspace path is unsafe")
	errWorkspaceSymlinkDenied = errors.New("workspace symlinks are not supported")
)

func OverlayWorkspaceTree(srcRoot, dstRoot string) error {
	srcRoot = strings.TrimSpace(srcRoot)
	if srcRoot == "" {
		return fmt.Errorf("workspace source is required")
	}
	info, err := os.Lstat(srcRoot)
	if err != nil {
		return fmt.Errorf("stat workspace source %q: %w", srcRoot, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errWorkspaceSymlinkDenied
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace source %q is not a directory", srcRoot)
	}
	return OverlayWorkspaceSubtree(os.DirFS(srcRoot), ".", dstRoot)
}

// OverlayWorkspaceSubtree copies a selected directory from a caller-provided filesystem.
func OverlayWorkspaceSubtree(source fs.FS, dir, dstRoot string) error {
	return copyWorkspaceFS(source, dir, dstRoot, "workspace", overlayFiles)
}

type managedInstructionsKey struct{}

// WithManagedInstructions makes a published template authoritative for
// instruction files, including files intentionally absent from the release.
func WithManagedInstructions(ctx context.Context) context.Context {
	return context.WithValue(ctx, managedInstructionsKey{}, true)
}

func EnsureEmbeddedWorkspace(ctx context.Context, templateRoot, dstRoot string) error {
	templateRoot = strings.Trim(strings.TrimSpace(templateRoot), "/")
	if templateRoot == "" {
		return os.MkdirAll(dstRoot, 0o755)
	}
	if _, err := fs.Stat(templateembed.FS(), templateembed.ManifestPath(templateRoot)); err != nil {
		return fmt.Errorf("stat embedded runtime template manifest %q: %w", templateRoot, err)
	}
	if managed, _ := ctx.Value(managedInstructionsKey{}).(bool); !managed {
		mode := seedFiles
		if templateRoot == templateembed.CodexManagerRoot {
			mode = seedManagerInstructions
		}
		if err := copyWorkspaceFS(templateembed.FS(), pathpkg.Join(templateRoot, templateembed.InstructionsDirName), dstRoot, "embedded instructions", mode); err != nil {
			return err
		}
	}
	for _, part := range []struct{ source, target string }{
		{templateembed.SkillsDirName, "skills"},
		{templateembed.MemoriesDirName, ""},
	} {
		source := pathpkg.Join(templateRoot, part.source)
		if _, err := fs.Stat(templateembed.FS(), source); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		target := dstRoot
		if part.target != "" {
			target = filepath.Join(dstRoot, part.target)
		}
		if err := copyWorkspaceFS(templateembed.FS(), source, target, "embedded "+part.source, seedFiles); err != nil {
			return err
		}
	}
	return nil
}

// RetiredManagerSkillNames identifies unchanged shipped copies in the old
// workspace or Codex home. Preserve custom skills even if their names match.
func RetiredManagerSkillNames(root string) []string {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	var names []string
	for name, digests := range map[string][]string{
		"agent-creator": {
			"19c80a8aa7dd680da33eb4b34906d21c159946382787da0feb4088c54591c26c", // 70836bae
			"767a3cc084991f142e6f5b1bde3691fb977c646d65928316cd52c435dc039066", // 120a4231
			"33d65e8963e22d5111df5c2f6041d136aff41bf75110548da00c422cfb33736c", // 65cf4941
			"78f35a30e67af4ae2b91029ee4241d5f47cf3d9d729a6f2b9133097bdcd6fb78", // 5a70c1c5
		},
		"agent-management": {
			"f3301361493456c769bee4fed722ef4687889791e01f9e01bfb7701dcc081efe", // ad85a5b3
			"e7bb9d6d44ffb97500dea98d64dc0322f5095f17b56841b14c26e61da2eb88eb", // 4a1eeeab
			"be0385c0fbef16d26e24e0b69036ae218b262bd354dbcc73c05e2453bb44b7e5", // d46d2731
			"ed864a9fa063a5f54a0ec3087762bf6577f2b962d27ca30a9371952c020b3460", // 9c2a57e5
		},
	} {
		dir := filepath.Join(root, name)
		// Don't read links or special files in a user-owned directory.
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() && path != dir && !(name == "agent-creator" && path == filepath.Join(dir, "agents")) {
				return fs.ErrInvalid
			}
			if !entry.IsDir() && !entry.Type().IsRegular() {
				return fs.ErrInvalid
			}
			return nil
		})
		if err != nil {
			continue
		}
		if hash, err := installstate.BundleSHA256(dir); err == nil && slices.Contains(digests, hash) {
			names = append(names, name)
		}
	}
	return names
}

func RemoveRetiredManagerSkills(root string) error {
	for _, name := range RetiredManagerSkillNames(root) {
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return fmt.Errorf("remove retired manager skill %q: %w", name, err)
		}
	}
	return nil
}

func EnsureWorkspaceProjectsMountpoint(workspaceRoot string) error {
	if workspaceRoot == "" {
		return fmt.Errorf("workspace root is required")
	}
	// Keep the nested projects bind mount target present after the runtime root mount hides image defaults.
	if err := os.MkdirAll(filepath.Join(workspaceRoot, "projects"), 0o755); err != nil {
		return fmt.Errorf("create workspace projects mountpoint: %w", err)
	}
	return nil
}

type copyMode uint8

const (
	seedFiles copyMode = iota
	seedManagerInstructions
	overlayFiles
)

// Bound duplicate suppression in long-running processes with many workspaces.
var legacyManagerWarnings = struct {
	sync.Mutex
	paths map[string]bool
}{paths: make(map[string]bool)}

func warnLegacyManagerCopy(path string) bool {
	match := IsLegacyManagerCopy(path)
	legacyManagerWarnings.Lock()
	defer legacyManagerWarnings.Unlock()
	paths := legacyManagerWarnings.paths
	if !match {
		delete(paths, path)
		return false
	}
	if paths[path] {
		return false
	}
	if len(paths) >= 1024 {
		clear(paths)
	}
	paths[path] = true
	return true
}

// IsLegacyManagerCopy checks the exact shipped bytes, not ownership.
func IsLegacyManagerCopy(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != templateembed.LegacyManagerSize {
		return false
	}
	raw, err := os.ReadFile(path)
	return err == nil && fmt.Sprintf("%x", sha256.Sum256(raw)) == templateembed.LegacyManagerDigest
}

func copyWorkspaceFS(srcFS fs.FS, root, dstRoot, label string, operation copyMode) error {
	if dstRoot == "" {
		return fmt.Errorf("workspace destination is required")
	}
	root = strings.TrimSpace(root)
	fileCount := 0
	return finalizeWorkspaceCopy(fs.WalkDir(srcFS, root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk %s %q: %w", label, root, walkErr)
		}
		if path == root {
			if d.Type()&os.ModeSymlink != 0 {
				return errWorkspaceSymlinkDenied
			}
			return nil
		}
		rel, err := workspaceFSRelativePath(root, path)
		if err != nil {
			return err
		}
		rel = filepath.FromSlash(rel)
		if err := validateWorkspaceRelativePath(rel); err != nil {
			return err
		}
		if rel == "" {
			return nil
		}
		dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", errWorkspaceSymlinkDenied, rel)
		}
		if d.IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return fmt.Errorf("create workspace dir %q: %w", dst, err)
			}
			return nil
		}
		// Codex loads the Manager template from its home before project rules.
		// Only omit the embedded source. Overlays and existing files are user-owned.
		if operation == seedManagerInstructions && rel == "AGENTS.md" {
			if warnLegacyManagerCopy(dst) {
				slog.Warn("possible legacy Manager duplicate preserved; verify ownership before offline migration (docs/releases/manager-instructions.zh.md)", "path", dst)
			}
			fileCount++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("read workspace file info %q: %w", path, err)
		}
		data, err := fs.ReadFile(srcFS, path)
		if err != nil {
			return fmt.Errorf("read workspace file %q: %w", path, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("create workspace parent %q: %w", filepath.Dir(dst), err)
		}
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		mode |= 0o200
		if operation != overlayFiles {
			if _, err := os.Stat(dst); err == nil {
				fileCount++
				return nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("stat workspace file %q: %w", dst, err)
			}
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			return fmt.Errorf("write workspace file %q: %w", dst, err)
		}
		fileCount++
		return nil
	}), fileCount)
}

func finalizeWorkspaceCopy(err error, fileCount int) error {
	if err != nil {
		return err
	}
	if fileCount == 0 {
		return errWorkspaceEmpty
	}
	return nil
}

func workspaceFSRelativePath(root, current string) (string, error) {
	root = strings.TrimSpace(root)
	current = strings.TrimSpace(current)
	if root == "" || current == "" {
		return "", errWorkspacePathUnsafe
	}
	if root == "." {
		return current, nil
	}
	rel := strings.TrimPrefix(current, root)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || rel == current {
		return "", fmt.Errorf("%w: %s", errWorkspacePathUnsafe, current)
	}
	return rel, nil
}

func validateWorkspaceRelativePath(rel string) error {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return errWorkspacePathUnsafe
	}
	slashed := filepath.ToSlash(rel)
	if cleaned := pathpkg.Clean(slashed); cleaned == "." || cleaned == ".." {
		return errWorkspacePathUnsafe
	}
	if strings.HasPrefix(slashed, "../") {
		return errWorkspacePathUnsafe
	}
	if strings.Contains("/"+slashed+"/", "/../") {
		return errWorkspacePathUnsafe
	}
	if strings.HasSuffix(slashed, "/..") {
		return errWorkspacePathUnsafe
	}
	rel = filepath.Clean(rel)
	if rel == "." || rel == ".." {
		return errWorkspacePathUnsafe
	}
	if filepath.IsAbs(rel) {
		return errWorkspacePathUnsafe
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errWorkspacePathUnsafe
	}
	return nil
}
