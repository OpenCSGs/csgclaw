package apps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/connectorcli"
	"csgclaw/internal/localstore"
	skill "csgclaw/internal/skill/state"
)

type scionRuntimeStub struct{ cliRuntimeStub }

func (*scionRuntimeStub) PlanSkills(_ string, bundle, version string, previous []skill.ManagedSkill, enabled bool) (skill.SkillPlan, error) {
	plan := skill.SkillPlan{Before: previous, Bundle: bundle}
	if !enabled {
		return plan, nil
	}
	digest, err := skill.DirectoryDigest(filepath.Join(bundle, "scion"))
	plan.After = []skill.ManagedSkill{{Name: "scion", Version: version, Digest: digest, Managed: true}}
	return plan, err
}

func TestScionCLIConnectAndProjectSkill(t *testing.T) {
	ctx := t.Context()
	const token = "scn_pat_fixture"
	statePath := filepath.Join(t.TempDir(), "state.json")
	rt := &scionRuntimeStub{cliRuntimeStub{running: map[string]bool{}, configured: map[string]*CLIProjection{}}}
	loggedIn := map[string]bool{}
	feishuStarted := make(chan struct{})
	var feishuID string
	s, err := NewService(statePath, Options{Runtime: rt, CLI: &CLIOptions{
		Install: func(ctx context.Context, root string, _ func(string)) (connectorcli.Package, error) {
			if filepath.Base(filepath.Dir(root)) == feishuID {
				close(feishuStarted)
				<-ctx.Done()
				return connectorcli.Package{}, ctx.Err()
			}
			return connectorcli.Package{Executable: filepath.Join(root, "scn"), Version: "0.1.31"}, nil
		},
		Run: func(_ context.Context, client connectorcli.Client, input io.Reader, args ...string) ([]byte, error) {
			if client.Env["SCION_CREDENTIALS_FILE"] != filepath.Join(client.ConfigDir, "credentials.json") || client.Env["SCION_TOKEN"] != "" {
				return nil, errors.New("unexpected Scion environment")
			}
			switch args[1] {
			case "login":
				if !slices.Equal(args, []string{"--json", "login", "https://scion.opencsg.com", "--with-token"}) || input == nil {
					return nil, errors.New("unexpected Scion login command")
				}
				data, err := io.ReadAll(input)
				if err != nil || string(data) != token+"\n" {
					return nil, errors.New("missing token on stdin")
				}
				loggedIn[client.ConfigDir] = true
			case "whoami":
				subject := "anonymous"
				if loggedIn[client.ConfigDir] {
					subject = "community-user"
				}
				return []byte(`{"schema":"scion.cli.whoami/v1","subject":"` + subject + `"}`), nil
			case "logout":
				delete(loggedIn, client.ConfigDir)
			default:
				return nil, errors.New("unexpected Scion command")
			}
			return nil, nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	feishu, err := s.EnsureFeishuCLI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	feishuID = feishu.InstallationID
	feishuOperation := startCLITest(t, s, feishuID, "connect", "connect-feishu")
	select {
	case <-feishuStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("Feishu operation did not reach its blocking stage")
	}
	resource, err := s.ensureCLI(ctx, "scion")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Bind(ctx, "worker", BindRequest{ResourceID: resource.InstallationID}); err == nil {
		t.Fatal("global Scion resource was granted without choosing a repository")
	}
	binding, err := s.AuthorizeScionBinding(ctx, "worker", resource.InstallationID, "alice/first", token, "scion-first", ScionAccountCredential{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.AuthorizeScionBinding(ctx, "another-worker", resource.InstallationID, "alice/second", token, "scion-second", ScionAccountCredential{})
	if err != nil {
		t.Fatal(err)
	}
	got := waitCLIBinding(t, s, binding.InstallationID, "worker")
	if got.Status != "connected" || got.ScionRepository != "alice/first" || len(got.Skills) != 1 || got.Skills[0].Name != "scion" {
		t.Fatalf("binding: %+v", got)
	}
	other = waitCLIBinding(t, s, other.InstallationID, "another-worker")
	if other.Status != "connected" || other.ScionRepository != "alice/second" {
		t.Fatalf("second binding: %+v", other)
	}
	projection, _, err := s.CLIProjection("worker", binding.ResourceID)
	if err != nil || projection == nil || !strings.HasSuffix(projection.Executable, "scn") {
		t.Fatalf("Scion runtime projection: %+v, %v", projection, err)
	}
	second, _, err := s.CLIProjection("another-worker", other.ResourceID)
	if err != nil || second == nil || second.ConfigDir == projection.ConfigDir {
		t.Fatal("different agents must have isolated credentials")
	}
	items, err := s.List(ctx, "")
	if err != nil || len(items) != 2 {
		t.Fatal("only Feishu and the global Scion account should be listed")
	}
	updated, err := s.AuthorizeScionBinding(ctx, "worker", resource.InstallationID, "alice/third", token, "scion-third", ScionAccountCredential{})
	if err != nil || updated.InstallationID != binding.InstallationID {
		t.Fatalf("expected the original binding to be updated: %v", err)
	}
	if got := waitCLIBinding(t, s, binding.InstallationID, "worker"); got.ScionRepository != "alice/third" {
		t.Fatalf("updated binding: %+v", got)
	}
	if got := waitCLIBinding(t, s, other.InstallationID, "another-worker"); got.ScionRepository != "alice/second" {
		t.Fatalf("other binding changed: %+v", got)
	}
	if _, err := s.AuthorizeScionBinding(ctx, "worker", resource.InstallationID, "", token, "scion-account", ScionAccountCredential{Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	got = waitCLIBinding(t, s, binding.InstallationID, "worker")
	if !got.Authorized || got.ScionRepository != "" {
		t.Fatalf("expected account access with no repository selection: %+v", got)
	}
	if err := s.InvalidateScionAccountBindings(); err != nil {
		t.Fatal(err)
	}
	if got := waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Authorized {
		t.Fatal("account token stayed authorized during rotation")
	}
	if got := waitCLIBinding(t, s, other.InstallationID, "another-worker"); !got.Authorized || got.ScionRepository != "alice/second" {
		t.Fatalf("account rotation changed the scoped binding: %+v", got)
	}
	if err := s.InvalidateScionBindings(); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshScionBinding(ctx, "worker", binding.InstallationID, "refresh-bob", ScionAccountCredential{Token: token, Subject: "bob"}); err != nil {
		t.Fatal(err)
	}
	if got = waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Operation != nil || got.Authorized {
		t.Fatalf("different account inherited the opt-in: %+v", got)
	}
	if err := s.RefreshScionBinding(ctx, "worker", binding.InstallationID, "refresh-alice", ScionAccountCredential{Token: token, Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	if got = waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Operation == nil || got.Operation.ID != "refresh-alice" || !got.Authorized {
		t.Fatalf("same account did not refresh the binding: %+v", got)
	}
	// Restore the other Agent's scoped credential for the expiry assertions below.
	if _, err := s.AuthorizeScionBinding(ctx, "another-worker", resource.InstallationID, "alice/second", token, "restore-scoped", ScionAccountCredential{}); err != nil {
		t.Fatal(err)
	}
	waitCLIBinding(t, s, other.InstallationID, "another-worker")
	// Simulate a restart after the operation is saved but before the login runs.
	s.scionWorkMu.Lock()
	op, err := s.StartCLI(ctx, binding.ResourceID, CLIRequest{
		Action: "login", OperationID: "interrupted-repository", Revision: got.Revision,
		Token: token, ScionRepository: "alice/interrupted", ScionExpiresAt: time.Now().Add(time.Hour),
	})
	if err == nil {
		s.mu.Lock()
		delete(s.cliTokens, op.SessionID)
		s.mu.Unlock()
	}
	s.scionWorkMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if failed := waitCLIOperation(t, s, binding.ResourceID, op); failed.Status != "failed" || failed.ErrorCode != "scion_token_required" {
		t.Fatalf("interrupted login: %+v", failed)
	}
	if projection, _, err := s.CLIProjection("worker", binding.ResourceID); projection != nil || err != nil {
		t.Fatalf("interrupted login projected the old credential: %+v, %v", projection, err)
	}
	state, err := os.ReadFile(statePath)
	if err != nil || bytes.Contains(state, []byte(token)) {
		t.Fatal("could not verify token exclusion from connector state")
	}
	// Model the failed applying stage from issue 522. The cleanup retry must
	// settle the per-Agent binding so startup admission no longer sees pending.
	s.mu.Lock()
	failedBinding := s.entries[binding.InstallationID]
	if failedBinding == nil {
		s.mu.Unlock()
		t.Fatal("Scion Agent binding disappeared")
	}
	failedState := copyJSON(failedBinding.record)
	failedState.CLIApply = &cliBinding{Pending: true, ResumeRecorded: true}
	failedState.LastErrorCode = "cleanup_pending"
	if err := s.persistLocked(binding.InstallationID, &failedState); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	failedBinding.record = failedState
	s.mu.Unlock()
	if got := waitCLIOperation(t, s, binding.ResourceID, startCLITest(t, s, binding.ResourceID, "disconnect", "disconnect-scion")); got.Status != "completed" {
		t.Fatalf("disconnect operation: %+v", got)
	}
	if err := s.CheckCLIReady("worker"); err != nil {
		t.Fatalf("agent remained blocked after Scion cleanup: %v", err)
	}
	if _, err := s.CancelCLI(ctx, feishuID, feishuOperation.SessionID); err != nil {
		t.Fatal(err)
	}
	if got := waitCLIOperation(t, s, feishuID, feishuOperation); got.Status != "cancelled" {
		t.Fatalf("Feishu operation: %+v", got)
	}
	got = waitCLIBinding(t, s, binding.InstallationID, "worker")
	if !waitCLIBinding(t, s, other.InstallationID, "another-worker").Authorized {
		t.Fatal("disconnecting one agent changed another agent")
	}
	if got.Authorized || len(got.Skills) != 0 {
		t.Fatalf("disconnected binding: %+v", got)
	}
	expired := time.Now().Add(-time.Minute)
	if err := s.editCLI(other.ResourceID, func(r *record) error {
		r.ScionExpiresAt = &expired
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if p, _, err := s.CLIProjection("another-worker", other.ResourceID); p != nil || err != nil {
		t.Fatalf("expired credential projected: %v, %v", p, err)
	}
	s.processConnectorWork(true)
	if got := waitCLIBinding(t, s, other.InstallationID, "another-worker"); got.Authorized || len(got.Skills) != 0 || got.ScionExpiresAt == nil {
		t.Fatalf("expired binding: %+v", got)
	}
	if err := s.InvalidateScionBindings(); err != nil {
		t.Fatal(err)
	}
	s.processConnectorWork(true)
	if got := waitCLIBinding(t, s, other.InstallationID, "another-worker"); got.ScionRepository != "alice/second" || got.Authorized {
		t.Fatalf("account disconnect must preserve repository choice: %+v", got)
	}
	if _, err := s.SetCLIEnabled(ctx, "worker", binding.InstallationID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshScionBinding(ctx, "worker", binding.InstallationID, "refresh-disabled", ScionAccountCredential{Token: token, Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	s.processConnectorWork(true)
	if got := waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Enabled || got.Operation != nil {
		t.Fatalf("account refresh touched a disabled binding: %+v", got)
	}
	if err := s.deleteCLIBinding(ctx, "another-worker", other.InstallationID); err != nil {
		t.Fatal(err)
	}
	s.processConnectorWork(true)
	if s.IsScionBindingResource(other.ResourceID) {
		t.Fatal("connector removal kept the private resource")
	}
	if err := s.DeleteAgent(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
	if s.IsScionBindingResource(binding.ResourceID) {
		t.Fatal("Agent deletion kept the private resource")
	}
	for _, dir := range []string{projection.ConfigDir, second.ConfigDir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("credential directory remains: %v", err)
		}
	}

}

func TestScionStartupRecoversInterruptedBindingRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scion.json")
	const bindingID = "binding"
	if err := localstore.WriteSection(path, installationsSection, map[string]any{
		bindingID: persistedRecord(record{
			Installation: Installation{InstallationID: bindingID, ResourceID: "removed-scion-resource", AgentID: "worker", Kind: KindCLI},
			CLIApply:     &cliBinding{Pending: true, Remove: true},
		}),
	}); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	var stored map[string]record
	if _, err := localstore.ReadSection(path, installationsSection, &stored); err != nil {
		t.Fatal(err)
	}
	if _, exists := stored[bindingID]; exists {
		t.Fatal("interrupted removal left a dangling binding")
	}
}
