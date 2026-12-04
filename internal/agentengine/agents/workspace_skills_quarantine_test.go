package agents

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/config"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/skill/installstate"
	skill "csgclaw/internal/skill/state"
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

// A direct skill write that arrives while a journal is pending must be rejected.
// Otherwise the install reports success, then the rollback moves the new copy
// into its rollback directory, restores the older copy and deletes the journal,
// and the installed skill is simply gone.
func TestCatalogInstallRejectedWhileSkillsTransactionPending(t *testing.T) {
	state := filepath.Join(t.TempDir(), "agents.json")
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", state, WithRuntime(fakeAgentRuntime{kind: RuntimeKindCodex}))
	if err != nil {
		t.Fatal(err)
	}
	svc.agents["agent-qa"] = Agent{ID: "agent-qa", Name: "qa", Role: RoleWorker, RuntimeKind: RuntimeKindCodex}

	home, err := svc.agentHomeDir("agent-qa")
	if err != nil {
		t.Fatal(err)
	}
	journal := workspaceSkillsTransactionRoot(home)
	preserved := filepath.Join(journal, "preserved", "hello", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(preserved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(preserved, []byte("# older copy\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	skillsRoot, err := svc.agentSkillsRoot("agent-qa", RuntimeKindCodex)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.installWorkerCatalog(context.Background(), "agent-qa", contract.CatalogInstall{Name: "hello", Archive: skillArchive(t, "hello")})
	if !errors.Is(err, errSkillsTransactionUnrecoverable) {
		t.Fatalf("installWorkerCatalog() error = %v, want the pending journal error", err)
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, "hello")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("skill was written while the journal was pending: %v", err)
	}
}

// Recovery of a valid journal can also fail transiently (here: both copies are
// missing, so Rollback cannot decide which one is authoritative; on Windows a
// file lock produces the same shape). The write must then be rejected with the
// recovery error, the journal must stay in place for the next retry, and the
// journal must not be treated as confirmed-invalid.
func TestCatalogInstallRejectedWhenJournalRecoveryFails(t *testing.T) {
	state := filepath.Join(t.TempDir(), "agents.json")
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", state, WithRuntime(fakeAgentRuntime{kind: RuntimeKindCodex}))
	if err != nil {
		t.Fatal(err)
	}
	svc.agents["agent-qa"] = Agent{ID: "agent-qa", Name: "qa", Role: RoleWorker, RuntimeKind: RuntimeKindCodex}

	home, err := svc.agentHomeDir("agent-qa")
	if err != nil {
		t.Fatal(err)
	}
	skillsRoot, err := svc.agentSkillsRoot("agent-qa", RuntimeKindCodex)
	if err != nil {
		t.Fatal(err)
	}
	journal := workspaceSkillsTransactionRoot(home)
	if err := os.MkdirAll(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	record := workspaceSkillsTransactionState{
		Version:    workspaceSkillsTransactionVersion,
		Phase:      workspaceSkillsStatePrepared,
		AgentID:    "agent-qa",
		SourceRoot: skillsRoot,
		TargetRoot: skillsRoot,
		SourceMode: uint32(0o755),
		Entries:    []workspaceSkillsPreservedEntry{{Name: "hello"}},
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(journal, workspaceSkillsStateFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}

	err = svc.installWorkerCatalog(context.Background(), "agent-qa", contract.CatalogInstall{Name: "hello", Archive: skillArchive(t, "hello")})
	if err == nil {
		t.Fatal("installWorkerCatalog() succeeded while journal recovery was failing")
	}
	if errors.Is(err, errSkillsTransactionUnrecoverable) {
		t.Fatalf("a structurally valid journal must not be classified as confirmed-invalid: %v", err)
	}
	if !strings.Contains(err.Error(), "both missing") {
		t.Fatalf("installWorkerCatalog() error = %v, want the recovery failure", err)
	}
	if _, err := os.Lstat(journal); err != nil {
		t.Fatalf("journal must stay in place for the next retry: %v", err)
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, "hello")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("skill was written while recovery was failing: %v", err)
	}
}

// Connector skill application moves and deletes skill directories directly, and
// template refresh rewrites the same tree, so both have to reject work for an
// agent with a pending journal.
func TestConnectorAndTemplateWritesRejectedWhileSkillsTransactionPending(t *testing.T) {
	state := filepath.Join(t.TempDir(), "agents.json")
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", state, WithRuntime(fakeAgentRuntime{kind: RuntimeKindCodex}))
	if err != nil {
		t.Fatal(err)
	}
	svc.agents["agent-qa"] = Agent{ID: "agent-qa", Name: "qa", Role: RoleWorker, RuntimeKind: RuntimeKindCodex}

	home, err := svc.agentHomeDir("agent-qa")
	if err != nil {
		t.Fatal(err)
	}
	journal := workspaceSkillsTransactionRoot(home)
	if err := os.MkdirAll(filepath.Join(journal, "preserved"), 0o700); err != nil {
		t.Fatal(err)
	}

	err = svc.ApplyConnectorSkills(context.Background(), "agent-qa", skill.SkillPlan{})
	if !errors.Is(err, errSkillsTransactionUnrecoverable) {
		t.Fatalf("ApplyConnectorSkills() error = %v, want the pending journal error", err)
	}
	if _, err := svc.refreshWorkerTemplate(context.Background(), "agent-qa", "ref"); !errors.Is(err, errSkillsTransactionUnrecoverable) {
		t.Fatalf("refreshWorkerTemplate() error = %v, want the pending journal error", err)
	}
}

// A valid journal has to be recovered before a same-name install. Otherwise the
// install succeeds, a later rollback moves the new copy into its rollback
// directory, restores the older copy and deletes the journal, and the installed
// skill silently disappears. This is the reviewer's same-name scenario, not just
// the missing-state.json branch.
func TestCatalogInstallIsNotSwallowedByPendingJournalRollback(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "agents.json")
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", statePath, WithRuntime(fakeAgentRuntime{kind: RuntimeKindCodex}))
	if err != nil {
		t.Fatal(err)
	}
	svc.agents["agent-qa"] = Agent{ID: "agent-qa", Name: "qa", Role: RoleWorker, RuntimeKind: RuntimeKindCodex}

	home, err := svc.agentHomeDir("agent-qa")
	if err != nil {
		t.Fatal(err)
	}
	skillsRoot, err := svc.agentSkillsRoot("agent-qa", RuntimeKindCodex)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	journal := workspaceSkillsTransactionRoot(home)
	preserved := filepath.Join(journal, "preserved", "hello", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(preserved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(preserved, []byte("# older copy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := workspaceSkillsTransactionState{
		Version:    workspaceSkillsTransactionVersion,
		Phase:      workspaceSkillsStatePrepared,
		AgentID:    "agent-qa",
		SourceRoot: skillsRoot,
		TargetRoot: skillsRoot,
		SourceMode: uint32(0o755),
		Entries:    []workspaceSkillsPreservedEntry{{Name: "hello"}},
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(journal, workspaceSkillsStateFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}

	install := contract.CatalogInstall{Name: "hello", Archive: skillArchive(t, "hello"), Replace: true}
	err = svc.installWorkerCatalog(context.Background(), "agent-qa", install)
	var conflict *installstate.SourceConflict
	if errors.As(err, &conflict) {
		// The recovered older copy has no origin record, so a real UI asks the
		// user before replacing it. Confirm and retry, as that flow does.
		install.Confirmation = conflict.Confirmation
		err = svc.installWorkerCatalog(context.Background(), "agent-qa", install)
	}
	if err != nil {
		t.Fatalf("installWorkerCatalog() error = %v", err)
	}
	if _, err := os.Lstat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("install left the journal pending, err=%v", err)
	}
	// On fixed code the install already recovered the journal, so this recovery
	// is a no-op. On the base commit it rolls the older copy back over the new
	// one and the installed skill disappears.
	if err := svc.recoverWorkspaceSkillsTransaction("agent-qa"); err != nil {
		t.Fatalf("recoverWorkspaceSkillsTransaction() error = %v", err)
	}
	got, err := os.ReadFile(filepath.Join(skillsRoot, "hello", "SKILL.md"))
	if err != nil {
		t.Fatalf("ReadFile(installed skill) error = %v", err)
	}
	if string(got) != "# hello\n" {
		t.Fatalf("installed skill = %q, want the newly installed copy", got)
	}
}

// EnsureSkillsWritable is the cross-package entry used by the skill-update API.
// It must finish a recoverable journal before the caller writes, not reject a
// healthy recovery path.
func TestEnsureSkillsWritableRecoversPendingTransaction(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "agents.json")
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", statePath, WithRuntime(fakeAgentRuntime{kind: RuntimeKindCodex}))
	if err != nil {
		t.Fatal(err)
	}
	svc.agents["agent-qa"] = Agent{ID: "agent-qa", Name: "qa", Role: RoleWorker, RuntimeKind: RuntimeKindCodex}

	home, err := svc.agentHomeDir("agent-qa")
	if err != nil {
		t.Fatal(err)
	}
	skillsRoot, err := svc.agentSkillsRoot("agent-qa", RuntimeKindCodex)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	journal := workspaceSkillsTransactionRoot(home)
	preserved := filepath.Join(journal, "preserved", "hello", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(preserved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(preserved, []byte("# older copy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := workspaceSkillsTransactionState{
		Version:    workspaceSkillsTransactionVersion,
		Phase:      workspaceSkillsStatePrepared,
		AgentID:    "agent-qa",
		SourceRoot: skillsRoot,
		TargetRoot: skillsRoot,
		SourceMode: uint32(0o755),
		Entries:    []workspaceSkillsPreservedEntry{{Name: "hello"}},
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(journal, workspaceSkillsStateFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := svc.WithAgentLifecycle(context.Background(), "agent-qa", func(context.Context) error {
		return svc.EnsureSkillsWritable("agent-qa")
	}); err != nil {
		t.Fatalf("EnsureSkillsWritable() error = %v", err)
	}
	if _, err := os.Lstat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("EnsureSkillsWritable() left the journal behind, err=%v", err)
	}
	got, err := os.ReadFile(filepath.Join(skillsRoot, "hello", "SKILL.md"))
	if err != nil {
		t.Fatalf("ReadFile(recovered skill) error = %v", err)
	}
	if string(got) != "# older copy\n" {
		t.Fatalf("recovered skill = %q, want the preserved copy", got)
	}
}

func skillArchive(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	entry, err := zw.Create(name + "/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("# " + name + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
