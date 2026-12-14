package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	runtimeworkspace "csgclaw/internal/runtime/workspace"
)

// MoveLegacyManagerInstructions requires an offline Manager and explicit
// confirmation of platform provenance. Never infer ownership from bytes alone.
func MoveLegacyManagerInstructions(ctx context.Context, agentHome string, restore bool) (string, error) {
	if !filepath.IsAbs(agentHome) {
		return "", fmt.Errorf("expected absolute Manager home")
	}
	r := &Runtime{}
	layout := r.Layout(agentHome)
	root := filepath.Dir(layout.WorkspaceRoot)
	for _, dir := range []string{root, layout.WorkspaceRoot, filepath.Dir(layout.InstructionsPath)} {
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("expected real directory %q", dir)
		}
	}
	target, unlock, err := r.lockManagerInstructions(ctx, layout.InstructionsPath)
	if err != nil {
		return "", err
	}
	defer unlock()
	// A stopped runtime can leave stale metadata. Only a live PID blocks
	// maintenance, but do not guess when metadata is unreadable.
	data, err := os.ReadFile(filepath.Join(root, runtimeFileName))
	if err == nil {
		var meta runtimeMetadata
		if err := json.Unmarshal(data, &meta); err != nil {
			return "", fmt.Errorf("cannot verify Manager state: %w", err)
		}
		if processAlive(meta.ProcessID) {
			return "", fmt.Errorf("stop the Manager before changing workspace instructions")
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	project := filepath.Join(layout.WorkspaceRoot, "AGENTS.md")
	backup := filepath.Join(root, "manager-v0.12.0.md.bak")
	src, dst := project, backup
	if restore {
		src, dst = backup, project
	} else {
		home, err := os.ReadFile(target)
		if err != nil {
			return "", err
		}
		before, _, found := splitManagerPolicy(string(home))
		base, err := managerTemplate()
		if err != nil {
			return "", err
		}
		if _, ok := refreshMarkedBase(before, string(base), ""); !found || !ok {
			return "", fmt.Errorf("unverified Manager home instructions; workspace preserved")
		}
	}
	if err := moveLegacyCopy(src, dst); err != nil {
		return "", err
	}
	return backup, nil
}

// A hard link preserves permissions and fails if the destination already
// exists. Persist and verify the second name before unlinking the first.
func moveLegacyCopy(src, dst string) error {
	if !runtimeworkspace.IsLegacyManagerCopy(src) {
		return fmt.Errorf("expected unmodified v0.12.0 Manager copy at %q", src)
	}
	if err := os.Link(src, dst); err != nil {
		return err
	}
	if err := syncManagerDirectory(filepath.Dir(dst)); err != nil {
		return err
	}
	a, err := os.Lstat(src)
	if err != nil {
		return err
	}
	b, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	if !os.SameFile(a, b) || !runtimeworkspace.IsLegacyManagerCopy(dst) {
		return fmt.Errorf("Manager copy changed during migration; inspect both files")
	}
	if err := os.Remove(src); err != nil {
		return err
	}
	return syncManagerDirectory(filepath.Dir(src))
}
