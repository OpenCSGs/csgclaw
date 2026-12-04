package localstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const OutdatedDataNoticeFileName = ".outdated_data_notice.json"

type OutdatedDataNotice struct {
	BackupPath string `json:"backup_path"`
	DetectedAt string `json:"detected_at"`
	Reason     string `json:"reason,omitempty"`
}

// DetectOutdatedStore performs a fast O(1) check for unsupported pre-typed-ID
// store layouts without scanning room session logs or thread files.
func DetectOutdatedStore(root string) (string, bool) {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" {
		return "", false
	}
	for _, rel := range []string{
		"models.json",
		filepath.Join("agents", "state.json"),
		filepath.Join("im", "participants.json"),
		"auth.json",
		filepath.Join("auth", "csghub.json"),
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			return fmt.Sprintf("legacy file %s", filepath.ToSlash(rel)), true
		}
	}
	if info, err := os.Stat(filepath.Join(root, "auth")); err == nil && info.IsDir() {
		return "legacy auth directory", true
	}
	state, err := readRootJSONMapIfExists(filepath.Join(root, RootStateFileName))
	if err != nil || len(state) == 0 {
		return "", false
	}
	if authSection, ok := state["auth"].(map[string]any); ok {
		if _, hasCSGHub := authSection["csghub"]; hasCSGHub {
			return "legacy auth.csghub state", true
		}
	}
	if providers, ok := state["model_providers"].(map[string]any); ok {
		for _, key := range []string{"default_model", "default", "providers"} {
			if _, ok := providers[key]; ok {
				return fmt.Sprintf("legacy model_providers.%s state", key), true
			}
		}
	}
	if agents, ok := state["agents"].(map[string]any); ok {
		if _, ok := agents["profile_defaults"]; ok {
			return "legacy agents.profile_defaults state", true
		}
		if items, ok := agents["items"].([]any); ok {
			for _, raw := range items {
				item, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				for _, key := range []string{"runtime_id", "runtime_kind", "box_id", "profile", "agent_profile", "profile_complete"} {
					if _, ok := item[key]; ok {
						return fmt.Sprintf("legacy agents.items[].%s state", key), true
					}
				}
			}
		}
	}
	return "", false
}

// ResetOutdatedStore moves all top-level entries of an outdated store directory
// (except runtime.lock) to a sibling "<root>_outdated" directory and writes a
// dismissible notice record in root. Keeping root and runtime.lock in place
// preserves instance-lock mutual exclusion across both legacy and new binaries.
func ResetOutdatedStore(root string, now func() time.Time) (*OutdatedDataNotice, error) {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" {
		return nil, fmt.Errorf("root is required")
	}
	reason, outdated := DetectOutdatedStore(root)
	if !outdated {
		return nil, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read outdated store %s: %w", root, err)
	}
	backupPath, err := nextOutdatedBackupPath(root)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(backupPath, 0o700); err != nil {
		return nil, fmt.Errorf("create outdated backup directory %s: %w", backupPath, err)
	}
	moved := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.EqualFold(name, runtimeLockFileName) {
			continue
		}
		src := filepath.Join(root, name)
		dst := filepath.Join(backupPath, name)
		if err := os.Rename(src, dst); err != nil {
			for i := len(moved) - 1; i >= 0; i-- {
				_ = os.Rename(filepath.Join(backupPath, moved[i]), filepath.Join(root, moved[i]))
			}
			_ = os.Remove(backupPath)
			return nil, fmt.Errorf("move outdated store entry %s to %s: %w", src, dst, err)
		}
		moved = append(moved, name)
	}
	clock := time.Now
	if now != nil {
		clock = now
	}
	notice := OutdatedDataNotice{
		BackupPath: backupPath,
		DetectedAt: clock().UTC().Format(time.RFC3339),
		Reason:     reason,
	}
	if err := writeOutdatedDataNotice(root, notice); err != nil {
		return nil, err
	}
	slog.Warn(
		"local data directory is outdated; backed up to outdated path and initialized a fresh directory",
		"source_dir", root,
		"backup_dir", backupPath,
		"reason", reason,
	)
	return &notice, nil
}

func ReadOutdatedDataNotice(root string) (*OutdatedDataNotice, error) {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(root, OutdatedDataNoticeFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read outdated data notice: %w", err)
	}
	var notice OutdatedDataNotice
	if err := json.Unmarshal(data, &notice); err != nil {
		return nil, fmt.Errorf("decode outdated data notice: %w", err)
	}
	if strings.TrimSpace(notice.BackupPath) == "" {
		return nil, nil
	}
	return &notice, nil
}

func DismissOutdatedDataNotice(root string) error {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" {
		return nil
	}
	if err := os.Remove(filepath.Join(root, OutdatedDataNoticeFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("dismiss outdated data notice: %w", err)
	}
	return nil
}

func nextOutdatedBackupPath(root string) (string, error) {
	base := root + "_outdated"
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		return base, nil
	} else if err != nil {
		return "", err
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no outdated backup path available for %s", root)
}

func writeOutdatedDataNotice(root string, notice OutdatedDataNotice) error {
	data, err := json.MarshalIndent(notice, "", "  ")
	if err != nil {
		return fmt.Errorf("encode outdated data notice: %w", err)
	}
	return os.WriteFile(filepath.Join(root, OutdatedDataNoticeFileName), append(data, '\n'), 0o600)
}

func readRootJSONMapIfExists(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}
