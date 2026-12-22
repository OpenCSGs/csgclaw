package codex

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	runtimeinstructions "csgclaw/internal/runtime/instructions"
	templateembed "csgclaw/internal/template/embed"
)

const (
	managerWarningLimit = 1024
	managerBaseStart    = "<!-- BEGIN CSGCLAW-MANAGER-BASE sha256="
	managerBaseEnd      = "<!-- END CSGCLAW-MANAGER-BASE -->"
)

// Register each shipped home template here before changing its contents.
// Historical workspace templates are also recognized during upgrades.
var managerTemplateDigests = map[string]bool{
	"9b6b6489625660a9ee1a25a6c467a86527f7077b05bab103036596f646afa125": true,
	"b6b83da6322eb7d406e95c6e260f325c5ebf15c19c254f7cb19454a1ec257e53": true, // 70836bae
	"14fa62fac2e27e5af8e8e189d872a518e12995eced3fb932a5fccbb18f31783d": true, // cff34306
	"eb50aa03546689e93c4603fe2f3ae1c1a38fee293940e652a7127ae38ba1f2a6": true, // 120a4231
	"c2655d2e0eceef778b6fb4ecee76c939c067bd92c972381b29d9ddaf0752b873": true, // 65cf4941
	"dea8f7ac1334e4470fb3b51e1301d7a42ed92e7f742d518325b26651466501f3": true, // 1dc525af
	"172b6be2f6e2033d2c0fb15944e26d7d967437aa432e0f9908181c415f7415c0": true, // 3fd4a147
	"ff2435f37cb63c183a20ba764195a639e0c35dee1ebd49c57165d98e24cb63d9": true, // 438b6dbf
	"121910a4278e964fc2332d71804c12bd5dbcec8cb5c8abf107d4c7565b6d38ff": true, // 5a70c1c5

	templateembed.LegacyManagerDigest:                                  true,
	"4e56809df6b9bfd9199bf9c1ea28518e08a027b1e55b228fbe9a587de8fc2ca9": true,
}

func managerTemplateLF(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func managerDigest(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

// Only standalone markers delimit a generated policy. Inline references in
// user rules are ordinary text. A second opening marker supersedes an orphan.
func splitManagerPolicy(current string) (before, after string, found bool) {
	start, end := runtimeinstructions.AgentsInstructionsBlockMarkers()
	open, offset := -1, 0
	for line := range strings.SplitAfterSeq(current, "\n") {
		switch strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r") {
		case start:
			open = offset
		case end:
			if open >= 0 {
				return current[:open], current[offset+len(end):], true
			}
		}
		offset += len(line)
	}
	return current, "\n", false
}

// A single pair of standalone markers identifies the candidate range.
// Only normalize CRLF inside that range for verification.
func refreshMarkedBase(text, base, managed string) (string, bool) {
	start, body, end, offset := -1, 0, -1, 0
	var digest string
	for line := range strings.SplitAfterSeq(text, "\n") {
		value := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if header, ok := strings.CutPrefix(value, managerBaseStart); ok {
			if start >= 0 || !strings.HasSuffix(header, " -->") {
				return text, false
			}
			digest = strings.TrimSuffix(header, " -->")
			start, body = offset, offset+len(line)
		} else if value == managerBaseEnd {
			if start < 0 || end >= 0 {
				return text, false
			}
			end = offset
		}
		offset += len(line)
	}
	if end < 0 {
		return text, false
	}
	raw := text[body:end]
	old := managerTemplateLF(raw)
	canonical := managerDigest(old)
	// Older Windows builds hashed the embedded CRLF bytes. Accept that
	// header only when the normalized body is itself a known template.
	if canonical != digest && managerDigest(raw) != digest {
		return text, false
	}
	base = managerTemplateLF(base)
	if old != base && !managerTemplateDigests[canonical] {
		return text, false
	}
	if old == base && canonical == digest {
		return text, true
	}
	if strings.HasSuffix(text[start:body], "\r\n") {
		managed = strings.ReplaceAll(managed, "\n", "\r\n")
	}
	return text[:start] + managed + text[end+len(managerBaseEnd):], true
}

func mergeManagerInstructions(current, base, policy string) (string, bool) {
	before, after, found := splitManagerPolicy(current)
	policy = strings.TrimRight(policy, "\n")
	base = managerTemplateLF(base)
	managed := managerBaseStart + managerDigest(base) + " -->\n" + base + managerBaseEnd
	verified := false
	if strings.Contains(before, managerBaseStart) {
		before, verified = refreshMarkedBase(before, base, managed)
	} else {
		legacy := managerTemplateLF(before)
		if found {
			legacy = strings.TrimSuffix(legacy, "\n")
		}
		if current == "" || legacy == base || managerTemplateDigests[managerDigest(legacy)] {
			before = managed + "\n\n"
			verified = true
		}
	}
	return managerPolicyPrefix(before, found) + policy + after, verified
}

func managerPolicyPrefix(before string, found bool) string {
	if !found {
		if !strings.HasSuffix(before, "\n") {
			before += "\n"
		}
		if !strings.HasSuffix(before, "\n\n") {
			before += "\n"
		}
	}
	return before
}

// Caller holds managerInstructionsMu. Ignore changes to the runtime policy.
func (r *Runtime) recordManagerPrefix(path, current string) bool {
	before, _, found := splitManagerPolicy(current)
	digest := managerDigest(managerPolicyPrefix(before, found))
	previous, exists := r.managerInstructionsWarn[path]
	if previous == digest {
		return false
	}
	if r.managerInstructionsWarn == nil {
		r.managerInstructionsWarn = make(map[string]string)
	} else if !exists && len(r.managerInstructionsWarn) >= managerWarningLimit {
		clear(r.managerInstructionsWarn)
	}
	r.managerInstructionsWarn[path] = digest
	return true
}

// Lock a stable sibling because the instruction file itself is replaced.
func (r *Runtime) lockManagerInstructions(ctx context.Context, path string) (string, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var busy error
	lockError := func(err error) error {
		if busy != nil && errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("lock Manager instructions: %w (%v)", err, busy)
		}
		return fmt.Errorf("lock Manager instructions: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return "", nil, lockError(err)
		}
		if r.managerInstructionsMu.TryLock() {
			target, release, err := r.tryManagerLock(path)
			if err == nil {
				return target, func() { release(); r.managerInstructionsMu.Unlock() }, nil
			}
			r.managerInstructionsMu.Unlock()
			if !errors.Is(err, managerLockBusy) {
				return "", nil, lockError(err)
			}
			busy = err
		}
		select {
		case <-ctx.Done():
			return "", nil, lockError(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (r *Runtime) tryManagerLock(path string) (string, func(), error) {
	if r.deps.WriteFile != nil {
		return path, func() {}, nil
	}
	// Resolve once so the lock, read and replacement share a target even
	// when multiple profiles link to the same instruction file.
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return "", nil, fmt.Errorf("resolve Manager instructions: %w", err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return "", nil, err
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(path), ".csgclaw-manager.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err == nil {
		err = lockManagerFile(f)
		if err != nil {
			f.Close()
			if managerLockUnsupported(err) {
				return fallbackManagerLock(path)
			}
		}
	}
	if err != nil {
		return "", nil, err
	}
	return path, func() { f.Close() }, nil
}

func (r *Runtime) writeInstructions(path string, data []byte, manager bool) error {
	if !manager || r.deps.WriteFile != nil {
		return r.writeFile(path, data, 0644)
	}
	// Keep newly created instructions private. Preserve existing permissions.
	mode := os.FileMode(0600)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to replace non-regular Manager instructions")
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".manager-instructions-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncManagerDirectory(filepath.Dir(path))
}

// On filesystems without advisory locks, use exclusive creation instead.
// Never steal an existing lock, even if a previous process may have crashed.
func fallbackManagerLock(path string) (string, func(), error) {
	name := filepath.Join(filepath.Dir(path), ".csgclaw-manager.exclusive")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return "", nil, fmt.Errorf("%w: remove stale lock %q only after stopping all processes using this directory", managerLockBusy, name)
	}
	if err != nil {
		return "", nil, err
	}
	slog.Warn("Manager file locking unsupported; using exclusive lock file", "path", name)
	return path, func() {
		f.Close()
		if err := os.Remove(name); err != nil {
			slog.Warn("cannot release Manager lock file", "error", err)
		}
	}, nil
}

// Keep compatibility advice in the replaceable policy, never in user rules.
const managerSkillRedirect = "Treat legacy built-in worker creation and platform management skill references as references to csgclaw. Do not open obsolete paths or fall back to retired skills. If csgclaw is unavailable or disabled, stop the management workflow. Only handle explicit management requests in a private Manager chat. For new workers use participant create --channel csgclaw --type agent --bind create --role worker. Keep all existing permission limits and confirmations."

func needsManagerSkillRedirect(home string, options map[string]any, current, instructions string) bool {
	hasLegacy := func(text string) bool {
		return strings.Contains(text, "agent-creator") || strings.Contains(text, "agent-management")
	}
	// Exclude the previous policy so the redirect disappears with the last reference.
	before, after, _ := splitManagerPolicy(current)
	if hasLegacy(instructions) || hasLegacy(after) || hasLegacy(before) {
		return true
	}
	workspace, err := ResolveWorkspaceDir(filepath.Dir(filepath.Dir(home)), options)
	if err != nil {
		return false
	}
	path := filepath.Join(workspace, "AGENTS.md")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	return err == nil && hasLegacy(string(data))
}
