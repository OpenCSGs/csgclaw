package agents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentruntime "csgclaw/internal/runtime"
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

// Only journals that are provably broken may be quarantined. A valid journal can
// fail to roll back because a skill file is briefly locked, and moving it aside
// would strand its skills in the backup for every later startup.
func TestSkillsTransactionRecoveryErrorClassification(t *testing.T) {
	cases := []struct {
		name          string
		build         func(t *testing.T, tempRoot string)
		unrecoverable bool
	}{
		{
			name: "missing state file",
			build: func(t *testing.T, tempRoot string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(tempRoot, "preserved"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			unrecoverable: true,
		},
		{
			name: "undecodable state file",
			build: func(t *testing.T, tempRoot string) {
				t.Helper()
				if err := os.MkdirAll(tempRoot, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(tempRoot, workspaceSkillsStateFileName), []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			unrecoverable: true,
		},
		{
			name: "unreadable state file",
			build: func(t *testing.T, tempRoot string) {
				t.Helper()
				// A directory where the state file belongs makes the read fail with
				// something other than ErrNotExist. Recovery cannot tell this apart
				// from a file locked by another process, so it must not quarantine.
				if err := os.MkdirAll(filepath.Join(tempRoot, workspaceSkillsStateFileName), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			unrecoverable: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			svc := &Controller{WorkspaceService: WorkspaceService{agentsRoot: root}}
			tempRoot := filepath.Join(root, ".agent-qa"+workspaceSkillsTransactionSuffix)
			tc.build(t, tempRoot)
			err := svc.recoverWorkspaceSkillsTransactionAt(tempRoot)
			if err == nil {
				t.Fatalf("recoverWorkspaceSkillsTransactionAt() = nil, want error")
			}
			if got := errors.Is(err, errSkillsTransactionUnrecoverable); got != tc.unrecoverable {
				t.Fatalf("unrecoverable = %v, want %v (err: %v)", got, tc.unrecoverable, err)
			}
		})
	}
}

// A failure that may be transient must leave the journal where it is so the next
// startup retries it, while startup itself still succeeds.
func TestRecoverWorkspaceSkillsTransactionsKeepsTransientFailureInPlace(t *testing.T) {
	root := t.TempDir()
	svc := &Controller{WorkspaceService: WorkspaceService{agentsRoot: root}}

	tempRoot := filepath.Join(root, ".agent-qa"+workspaceSkillsTransactionSuffix)
	if err := os.MkdirAll(filepath.Join(tempRoot, workspaceSkillsStateFileName), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := svc.recoverWorkspaceSkillsTransactions(); err != nil {
		t.Fatalf("recoverWorkspaceSkillsTransactions() error = %v", err)
	}
	if _, err := os.Stat(tempRoot); err != nil {
		t.Fatalf("transaction was moved out of the recovery path: %v", err)
	}
	matches, err := filepath.Glob(tempRoot + ".unreadable-*")
	if err != nil || len(matches) != 0 {
		t.Fatalf("transient failure was quarantined: %v, %v", matches, err)
	}
}

// The retry window is only 150 ms. If a Windows handle outlives it the rename
// keeps failing, and startup must still continue: the journal is already known
// to be broken, so leaving it in place costs nothing and the next startup retries
// the move. This is the reported missing-state.json + empty preserved/ layout.
func TestRecoverWorkspaceSkillsTransactionsContinuesWhenQuarantineRenameFails(t *testing.T) {
	root := t.TempDir()
	svc := &Controller{WorkspaceService: WorkspaceService{agentsRoot: root}}

	broken := filepath.Join(root, ".agent-qa"+workspaceSkillsTransactionSuffix)
	if err := os.MkdirAll(filepath.Join(broken, "preserved"), 0o700); err != nil {
		t.Fatal(err)
	}

	held := errors.New("directory is still held open")
	rename := func(string, string) error { return held }
	if err := svc.recoverWorkspaceSkillsTransactionsWith(rename); err != nil {
		t.Fatalf("recoverWorkspaceSkillsTransactionsWith() error = %v, want nil", err)
	}
	if _, err := os.Stat(broken); err != nil {
		t.Fatalf("broken journal should stay where it is: %v", err)
	}
	matches, globErr := filepath.Glob(broken + ".unreadable-*")
	if globErr != nil || len(matches) != 0 {
		t.Fatalf("failed rename must not produce a quarantine directory: %v, %v", matches, globErr)
	}

	// A later startup that still cannot move it must keep starting too.
	if err := svc.recoverWorkspaceSkillsTransactionsWith(rename); err != nil {
		t.Fatalf("second recoverWorkspaceSkillsTransactionsWith() error = %v, want nil", err)
	}
}

// A journal left pending in a workspace means a rollback may have moved only some
// entries. The affected agent must not provision a runtime or upgrade its skills
// on top of that mixed state; other agents are unaffected.
func TestProvisionRuntimeBlockedByPendingSkillsTransaction(t *testing.T) {
	root := t.TempDir()
	svc := &Controller{WorkspaceService: WorkspaceService{agentsRoot: root}}

	journal := filepath.Join(root, ".agent-qa"+workspaceSkillsTransactionSuffix)
	if err := os.MkdirAll(filepath.Join(journal, "preserved"), 0o700); err != nil {
		t.Fatal(err)
	}

	provisioned := false
	rt := fakeAgentRuntime{
		kind: RuntimeKindCodex,
		provision: func(context.Context, agentruntime.ProvisionRequest) error {
			provisioned = true
			return nil
		},
	}
	got := Agent{ID: "agent-qa", Name: "qa", RuntimeKind: RuntimeKindCodex}
	err := svc.provisionRuntimeForAgentWithPrevious(context.Background(), rt, got, nil, "")
	if err == nil {
		t.Fatal("provisionRuntimeForAgentWithPrevious() = nil, want recovery error")
	}
	if provisioned {
		t.Fatalf("runtime was provisioned while the journal was pending: %v", err)
	}
}
