package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	if err := moveLegacyCopy(src, dst, runtimeworkspace.IsLegacyManagerCopy); err != nil {
		return "", err
	}
	return backup, nil
}

// After interruption the destination may already be the second hard link.
// Resume only after verifying the inode and the shipped contents again.
func moveLegacyCopy(src, dst string, matches func(string) bool) error {
	if !matches(src) {
		return fmt.Errorf("expected unmodified Manager copy at %q", src)
	}
	if err := os.Link(src, dst); err != nil && !errors.Is(err, os.ErrExist) {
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
	if !os.SameFile(a, b) || !matches(dst) {
		return fmt.Errorf("Manager copy changed during migration; inspect both files")
	}
	if err := os.Remove(src); err != nil {
		return err
	}
	return syncManagerDirectory(filepath.Dir(src))
}

// Migrate only the default Manager workspace with corroborating shipped skills.
// Unrecognized project rules (including appended text) stay in place.
func migrateManagerWorkspace(home string) error {
	root := filepath.Dir(home)
	if filepath.Base(root) != hostStateDirName || filepath.Base(home) != homeDirName {
		return nil
	}
	workspace := filepath.Join(root, workspaceDirName)
	for _, dir := range []string{root, home, workspace} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return nil
		}
	}
	skills := filepath.Join(workspace, "skills")
	if len(runtimeworkspace.RetiredManagerSkillNames(skills)) == 0 {
		return nil
	}
	if err := backupRetiredManagerRules(filepath.Join(workspace, "AGENTS.md"), root); err != nil {
		return err
	}
	return runtimeworkspace.RemoveRetiredManagerSkills(skills)
}

func retiredManagerDigest(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 {
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	text := string(raw)
	digest := managerDigest(text)
	if !managerTemplateDigests[managerDigest(managerTemplateLF(text))] || !(strings.Contains(text, "agent-creator") || strings.Contains(text, "agent-management")) {
		return "", nil
	}
	return digest, nil
}

func backupRetiredManagerRules(project, root string) error {
	digest, err := retiredManagerDigest(project)
	if err != nil || digest == "" {
		return err
	}
	backup := filepath.Join(root, "manager-workspace-"+digest+".md.bak")
	return moveLegacyCopy(project, backup, func(path string) bool {
		got, err := retiredManagerDigest(path)
		return err == nil && got == digest
	})
}
