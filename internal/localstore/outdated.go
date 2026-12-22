package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"csgclaw/internal/jsonfile"
)

const (
	OutdatedDataNoticeFileName   = ".outdated_data_notice.json"
	outdatedResetJournalFileName = ".outdated_reset_in_progress.json"
	outdatedResetJournalTmpName  = ".outdated_reset_in_progress.json.tmp"
)

type OutdatedDataNotice struct {
	ModelsOnly bool   `json:"models_only,omitempty"`
	BackupPath string `json:"backup_path"`
	DetectedAt string `json:"detected_at"`
	Reason     string `json:"reason,omitempty"`
}

type outdatedResetJournal struct {
	ModelsOnly bool   `json:"models_only,omitempty"`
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
	if err != nil {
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
	// An orphaned model catalog is not evidence that the agent or message
	// schemas are obsolete. Consider it only after checking every strong marker.
	if _, err := os.Lstat(filepath.Join(root, "models.json")); err == nil {
		return legacyModelsReason, true
	}
	return "", false
}

const legacyModelsReason = "legacy file models.json"

// ResetOutdatedStore isolates a lone legacy catalog or moves the obsolete store
// (except store locks) to a sibling "<root>_outdated" directory and writes a
// dismissible notice record in root. Keeping root and runtime.lock in place
// preserves instance-lock mutual exclusion across both legacy and new binaries.
// Reset intent is journaled before the first move so an interrupted reset is
// resumed on the next startup even if the original legacy marker was already moved.
func ResetOutdatedStore(root string, now func() time.Time) (*OutdatedDataNotice, error) {
	root = filepath.Clean(strings.TrimSpace(root))
	if root == "" {
		return nil, fmt.Errorf("root is required")
	}
	var notice *OutdatedDataNotice
	err := WithRootStateLock(context.Background(), root, func() error {
		var err error
		notice, err = resetOutdatedStoreLocked(root, now)
		return err
	})
	return notice, err
}

func resetOutdatedStoreLocked(root string, now func() time.Time) (*OutdatedDataNotice, error) {
	journal, resuming, err := readOutdatedResetJournal(root)
	if err != nil {
		return nil, err
	}
	if resuming {
		if err := os.MkdirAll(journal.BackupPath, 0o700); err != nil {
			return nil, fmt.Errorf("ensure outdated backup directory %s: %w", journal.BackupPath, err)
		}
	} else {
		reason, outdated := DetectOutdatedStore(root)
		if !outdated {
			return nil, nil
		}
		backupPath, err := nextOutdatedBackupPath(root)
		if err != nil {
			return nil, err
		}
		if err := os.Mkdir(backupPath, 0o700); err != nil {
			return nil, fmt.Errorf("create outdated backup directory %s: %w", backupPath, err)
		}
		clock := time.Now
		if now != nil {
			clock = now
		}
		journal = outdatedResetJournal{
			ModelsOnly: reason == legacyModelsReason,
			BackupPath: backupPath,
			DetectedAt: clock().UTC().Format(time.RFC3339),
			Reason:     reason,
		}
		if err := writeOutdatedResetJournal(root, journal); err != nil {
			_ = os.Remove(backupPath)
			return nil, err
		}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read outdated store %s: %w", root, err)
	}
	type movedEntry struct {
		src string
		dst string
	}
	moved := make([]movedEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if isStoreLock(name) || name == outdatedResetJournalFileName {
			continue
		}
		if name == outdatedResetJournalTmpName {
			_ = os.Remove(filepath.Join(root, name))
			continue
		}
		if resuming && name == OutdatedDataNoticeFileName {
			continue
		}
		if journal.ModelsOnly && name != "models.json" {
			// Windows and default macOS volumes may return different casing.
			if !strings.EqualFold(name, "models.json") {
				continue
			}
			expected, statErr := os.Lstat(filepath.Join(root, "models.json"))
			actual, infoErr := entry.Info()
			if statErr != nil || infoErr != nil || !os.SameFile(expected, actual) {
				continue
			}
		}
		src := filepath.Join(root, name)
		dst, err := nextOutdatedEntryPath(journal.BackupPath, name)
		if err != nil {
			return nil, fmt.Errorf("choose outdated backup destination for %s: %w", src, err)
		}
		if err := os.Rename(src, dst); err != nil {
			if !resuming {
				rollbackOK := true
				for i := len(moved) - 1; i >= 0; i-- {
					if rbErr := os.Rename(moved[i].dst, moved[i].src); rbErr != nil {
						rollbackOK = false
					}
				}
				if rollbackOK {
					_ = os.Remove(journal.BackupPath)
					_ = removeOutdatedResetJournal(root)
				}
			}
			return nil, fmt.Errorf("move outdated store entry %s to %s: %w", src, dst, err)
		}
		moved = append(moved, movedEntry{src: src, dst: dst})
	}

	notice := OutdatedDataNotice{
		ModelsOnly: journal.ModelsOnly,
		BackupPath: journal.BackupPath,
		DetectedAt: journal.DetectedAt,
		Reason:     journal.Reason,
	}
	if err := writeOutdatedDataNotice(root, notice); err != nil {
		return nil, err
	}
	if err := removeOutdatedResetJournal(root); err != nil {
		return nil, err
	}
	slog.Warn(
		"legacy data moved to backup",
		"source_dir", root,
		"backup_dir", journal.BackupPath,
		"reason", journal.Reason,
		"resumed", resuming,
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

func nextOutdatedEntryPath(backupDir, name string) (string, error) {
	dst := filepath.Join(backupDir, name)
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return dst, nil
	} else if err != nil {
		return "", err
	}
	for i := 1; i < 1000; i++ {
		candidate := filepath.Join(backupDir, fmt.Sprintf("%s.conflict-%d", name, i))
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no non-conflicting backup path available for %s in %s", name, backupDir)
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

func readOutdatedResetJournal(root string) (outdatedResetJournal, bool, error) {
	path := filepath.Join(root, outdatedResetJournalFileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return outdatedResetJournal{}, false, nil
	}
	if err != nil {
		return outdatedResetJournal{}, false, fmt.Errorf("read outdated reset journal: %w", err)
	}
	var journal outdatedResetJournal
	if err := json.Unmarshal(data, &journal); err != nil {
		return outdatedResetJournal{}, false, fmt.Errorf("decode outdated reset journal: %w", err)
	}
	journal.BackupPath = filepath.Clean(strings.TrimSpace(journal.BackupPath))
	if journal.BackupPath == "" || journal.BackupPath == "." {
		return outdatedResetJournal{}, false, fmt.Errorf("decode outdated reset journal: missing backup_path")
	}
	return journal, true, nil
}

func writeOutdatedResetJournal(root string, journal outdatedResetJournal) error {
	data, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return fmt.Errorf("encode outdated reset journal: %w", err)
	}
	tmpPath := filepath.Join(root, outdatedResetJournalTmpName)
	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write outdated reset journal temp file: %w", err)
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write outdated reset journal temp file: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("sync outdated reset journal temp file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close outdated reset journal temp file: %w", err)
	}
	finalPath := filepath.Join(root, outdatedResetJournalFileName)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit outdated reset journal: %w", err)
	}
	return nil
}

func removeOutdatedResetJournal(root string) error {
	if err := os.Remove(filepath.Join(root, outdatedResetJournalFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove outdated reset journal: %w", err)
	}
	return nil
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
	if err := json.Unmarshal(jsonfile.TrimUTF8BOM(data), &out); err != nil {
		return nil, err
	}
	return out, nil
}
