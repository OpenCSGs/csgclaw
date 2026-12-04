package agents

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"

	templateembed "csgclaw/internal/template/embed"
)

var (
	ErrWorkspaceEmpty         = errors.New("workspace must contain at least one file")
	ErrWorkspacePathUnsafe    = errors.New("workspace path is unsafe")
	ErrWorkspaceSymlinkDenied = errors.New("workspace symlinks are not supported")
)

// managerGatewayMatch reports whether a request targets the built-in manager,
// by agent name and bot id.
func managerGatewayMatch(name, botID string) bool {
	return strings.EqualFold(strings.TrimSpace(name), ManagerName) || strings.TrimSpace(botID) == ManagerUserID
}

func workspaceTemplateForAgent(name, botID string) (string, error) {
	if managerGatewayMatch(name, botID) {
		return templateembed.Resolve(RuntimeKindCodex, RoleManager)
	}
	return templateembed.Resolve(RuntimeKindCodex, RoleWorker)
}

func resolveRuntimeTemplateRoot(runtimeKind, role string) (string, error) {

	return templateembed.Resolve(runtimeKind, role)
}

func runtimeTemplateManifestPath(templateRoot string) string {
	return templateembed.ManifestPath(templateRoot)
}

func runtimeTemplateWorkspacePath(templateRoot string) string {
	return templateembed.WorkspacePath(templateRoot)
}

func ensureWorkspaceAtRoot(hostRoot, template string) (string, error) {
	if strings.TrimSpace(template) == "" {
		return "", fmt.Errorf("workspace template is required")
	}
	if err := os.MkdirAll(hostRoot, 0o755); err != nil {
		return "", fmt.Errorf("create agent workspace dir: %w", err)
	}
	if err := copyEmbeddedTree(template, hostRoot); err != nil {
		return "", err
	}
	return hostRoot, nil
}

// Host template instructions and memory are provisioned separately. A valid
// template can therefore leave no files to overlay into the working directory.
func workspaceOverlayHasFiles(root string) (bool, error) {
	hasFiles := false
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			hasFiles = true
			return fs.SkipAll
		}
		return nil
	})
	return hasFiles, err
}

func copyEmbeddedTree(templateRoot, dstRoot string) error {
	templateRoot = strings.Trim(strings.TrimSpace(templateRoot), "/")
	if templateRoot == "" {
		return fmt.Errorf("runtime template root is required")
	}
	if _, err := fs.Stat(templateembed.FS(), runtimeTemplateManifestPath(templateRoot)); err != nil {
		return fmt.Errorf("stat embedded runtime template manifest %q: %w", templateRoot, err)
	}
	root := runtimeTemplateWorkspacePath(templateRoot)
	if err := copyWorkspaceFS(templateembed.FS(), pathpkg.Join(root, templateembed.InstructionsDirName), dstRoot, "embedded instructions", false); err != nil {
		return err
	}
	for _, part := range []struct{ source, target string }{
		{templateembed.SkillsDirName, "skills"},
		{templateembed.MemoriesDirName, ""},
	} {
		source := pathpkg.Join(root, part.source)
		if _, err := fs.Stat(templateembed.FS(), source); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		target := dstRoot
		if part.target != "" {
			target = filepath.Join(dstRoot, part.target)
		}
		if err := copyWorkspaceFS(templateembed.FS(), source, target, "embedded "+part.source, false); err != nil {
			return err
		}
	}
	return nil
}

func overlayWorkspaceTree(srcRoot, dstRoot string) error {
	srcRoot = strings.TrimSpace(srcRoot)
	if srcRoot == "" {
		return fmt.Errorf("workspace source is required")
	}
	info, err := os.Lstat(srcRoot)
	if err != nil {
		return fmt.Errorf("stat workspace source %q: %w", srcRoot, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrWorkspaceSymlinkDenied
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace source %q is not a directory", srcRoot)
	}
	return copyWorkspaceFS(os.DirFS(srcRoot), ".", dstRoot, "workspace", true)
}

func validateWorkspaceSkillsTree(root string) (int, error) {
	count := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk workspace skills %q: %w", root, walkErr)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrWorkspaceSymlinkDenied, path)
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolve workspace skills path %q: %w", path, err)
		}
		if err := validateWorkspaceRelativePath(rel); err != nil {
			return err
		}
		count++
		return nil
	})
	return count, err
}

func validateWorkspaceSkillEntryName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || filepath.Base(name) != name {
		return fmt.Errorf("%w: %s", ErrWorkspacePathUnsafe, name)
	}
	return validateWorkspaceRelativePath(name)
}

func (s *Controller) refreshGatewayTemplateSkills(agentID, runtimeKind, role string) error {
	runtimeKind = strings.TrimSpace(runtimeKind)
	if !isGatewayRuntimeKind(runtimeKind) {
		return nil
	}
	if err := s.recoverPendingSkillsTransaction(agentID); err != nil {
		return err
	}
	skillsRoot, err := s.agentSkillsRoot(agentID, runtimeKind)
	if err != nil {
		return err
	}
	templateNames, err := managedWorkspaceSkillNames(runtimeKind, role)
	if err != nil {
		return err
	}
	for name := range templateNames {
		if err := os.RemoveAll(filepath.Join(skillsRoot, name)); err != nil {
			return fmt.Errorf("remove template skill %q: %w", name, err)
		}
	}
	return nil
}

func recreateTemplateRole(a Agent) string {
	if isManagerAgent(a) {
		return RoleManager
	}
	if role := normalizeRole(a.Role); role == RoleManager || role == RoleWorker {
		return role
	}
	return RoleWorker
}

func templateWorkspaceSkillNames(runtimeKind, role string) (map[string]struct{}, error) {
	names := map[string]struct{}{}
	templateRoot, err := resolveRuntimeTemplateRoot(runtimeKind, role)
	if err != nil {
		return names, err
	}
	if templateRoot == "" {
		return names, nil
	}
	skillsRoot := pathpkg.Join(runtimeTemplateWorkspacePath(templateRoot), templateembed.SkillsDirName)
	entries, err := fs.ReadDir(templateembed.FS(), skillsRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return names, fmt.Errorf("read template skills: %w", err)
	}
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name())
		if name != "" {
			names[name] = struct{}{}
		}
	}
	return names, nil
}

func managedWorkspaceSkillNames(runtimeKind, role string) (map[string]struct{}, error) {
	names, err := templateWorkspaceSkillNames(runtimeKind, role)
	if err != nil {
		return nil, err
	}
	systemNames, err := defaultSystemSkillNames()
	if err != nil {
		return nil, err
	}
	for _, name := range systemNames {
		names[name] = struct{}{}
	}
	return names, nil
}

func copyWorkspaceFS(srcFS fs.FS, root, dstRoot, label string, overwrite bool) error {
	dstRoot = strings.TrimSpace(dstRoot)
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
				return ErrWorkspaceSymlinkDenied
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
			return fmt.Errorf("%w: %s", ErrWorkspaceSymlinkDenied, rel)
		}
		if d.IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return fmt.Errorf("create workspace dir %q: %w", dst, err)
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("read embedded workspace file info %q: %w", path, err)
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
		if !overwrite {
			if existing, err := os.Lstat(dst); err == nil {
				if existing.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("%w: %s", ErrWorkspaceSymlinkDenied, rel)
				}
				fileCount++
				return nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("stat workspace file %q: %w", dst, err)
			}
		}
		var restoreMode os.FileMode
		if overwrite {
			existing, err := os.Lstat(dst)
			switch {
			case err == nil:
				if existing.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("%w: %s", ErrWorkspaceSymlinkDenied, rel)
				}
				if !existing.Mode().IsRegular() {
					return fmt.Errorf("workspace destination %q is not a regular file", dst)
				}
				existingData, readErr := os.ReadFile(dst)
				if readErr != nil {
					return fmt.Errorf("read existing workspace file %q: %w", dst, readErr)
				}
				if bytes.Equal(existingData, data) {
					fileCount++
					return nil
				}
				if existing.Mode().Perm()&0o200 == 0 {
					restoreMode = existing.Mode().Perm()
					if err := os.Chmod(dst, restoreMode|0o200); err != nil {
						return fmt.Errorf("make workspace file writable %q: %w", dst, err)
					}
				}
			case errors.Is(err, os.ErrNotExist):
			default:
				return fmt.Errorf("stat workspace file %q: %w", dst, err)
			}
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			if restoreMode != 0 {
				_ = os.Chmod(dst, restoreMode)
			}
			return fmt.Errorf("write workspace file %q: %w", dst, err)
		}
		if err := os.Chmod(dst, mode); err != nil {
			return fmt.Errorf("set workspace file mode %q: %w", dst, err)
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
		return ErrWorkspaceEmpty
	}
	return nil
}

func workspaceFSRelativePath(root, current string) (string, error) {
	root = strings.TrimSpace(root)
	current = strings.TrimSpace(current)
	if root == "" || current == "" {
		return "", ErrWorkspacePathUnsafe
	}
	if root == "." {
		return current, nil
	}
	rel := strings.TrimPrefix(current, root)
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" || rel == current {
		return "", fmt.Errorf("%w: %s", ErrWorkspacePathUnsafe, current)
	}
	return rel, nil
}

func validateWorkspaceRelativePath(rel string) error {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ErrWorkspacePathUnsafe
	}
	slashed := filepath.ToSlash(rel)
	if cleaned := pathpkg.Clean(slashed); cleaned == "." || cleaned == ".." {
		return ErrWorkspacePathUnsafe
	}
	if strings.HasPrefix(slashed, "../") {
		return ErrWorkspacePathUnsafe
	}
	if strings.Contains("/"+slashed+"/", "/../") {
		return ErrWorkspacePathUnsafe
	}
	if strings.HasSuffix(slashed, "/..") {
		return ErrWorkspacePathUnsafe
	}
	rel = filepath.Clean(rel)
	if rel == "." || rel == ".." {
		return ErrWorkspacePathUnsafe
	}
	if filepath.IsAbs(rel) {
		return ErrWorkspacePathUnsafe
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ErrWorkspacePathUnsafe
	}
	if strings.Contains(rel, string(filepath.Separator)+".."+string(filepath.Separator)) {
		return ErrWorkspacePathUnsafe
	}
	if strings.HasSuffix(rel, string(filepath.Separator)+"..") {
		return ErrWorkspacePathUnsafe
	}
	if cleaned := pathpkg.Clean(filepath.ToSlash(rel)); cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ErrWorkspacePathUnsafe
	}
	return nil
}
