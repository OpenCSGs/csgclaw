package agents

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An unreadable leftover transaction used to abort controller construction, and
// therefore the whole desktop app, even when the affected agent no longer
// existed. Recovery must keep starting and keep the preserved data.
func TestRecoverWorkspaceSkillsTransactionsQuarantinesUnreadableJournal(t *testing.T) {
	root := t.TempDir()
	svc := &Controller{WorkspaceService: WorkspaceService{agentsRoot: root}}

	broken := filepath.Join(root, ".agent-qa"+workspaceSkillsTransactionSuffix)
	keptFile := filepath.Join(broken, "preserved", "custom", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(keptFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keptFile, []byte("# kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := svc.recoverWorkspaceSkillsTransactions(); err != nil {
		t.Fatalf("recoverWorkspaceSkillsTransactions() error = %v", err)
	}
	if _, err := os.Stat(broken); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unreadable transaction still sits in the recovery path: %v", err)
	}

	matches, err := filepath.Glob(broken + ".unreadable-*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("quarantined transaction = %v, %v", matches, err)
	}
	if data, err := os.ReadFile(filepath.Join(matches[0], "preserved", "custom", "SKILL.md")); err != nil || string(data) != "# kept\n" {
		t.Fatalf("quarantined skill content = %q, %v", string(data), err)
	}

	// The quarantine name must stay out of the next scan.
	if err := svc.recoverWorkspaceSkillsTransactions(); err != nil {
		t.Fatalf("second recoverWorkspaceSkillsTransactions() error = %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), workspaceSkillsTransactionSuffix) {
			t.Fatalf("quarantined directory still matches the recovery scan: %s", entry.Name())
		}
	}
}

// The reported failure: a directory that only contains an empty preserved/.
func TestRecoverWorkspaceSkillsTransactionsQuarantinesEmptyPreservedDir(t *testing.T) {
	root := t.TempDir()
	svc := &Controller{WorkspaceService: WorkspaceService{agentsRoot: root}}

	broken := filepath.Join(root, ".agent-qa"+workspaceSkillsTransactionSuffix)
	if err := os.MkdirAll(filepath.Join(broken, "preserved"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := svc.recoverWorkspaceSkillsTransactions(); err != nil {
		t.Fatalf("recoverWorkspaceSkillsTransactions() error = %v", err)
	}
	if _, err := os.Stat(broken); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty transaction directory remains: %v", err)
	}
}
