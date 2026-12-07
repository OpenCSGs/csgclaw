package apps

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/connectorcli"
	skill "csgclaw/internal/skill/state"
)

// bindingPlanRuntime records plans and writes real bundle digests so the test
// can tell v2 from v3 without depending on a connector process.
type bindingPlanRuntime struct {
	cliRuntimeStub
	applied       []skill.SkillPlan
	rejectEnabled bool
}

func (r *bindingPlanRuntime) PlanSkills(_ string, bundle, version string, previous []skill.ManagedSkill, enabled bool) (skill.SkillPlan, error) {
	plan := skill.SkillPlan{Before: previous, Bundle: bundle, Enabled: enabled}
	if !enabled {
		return plan, nil
	}
	entries, err := os.ReadDir(bundle)
	if err != nil {
		return plan, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		digest, err := skill.DirectoryDigest(filepath.Join(bundle, entry.Name()))
		if err != nil {
			return plan, err
		}
		plan.After = append(plan.After, skill.ManagedSkill{Name: entry.Name(), Version: version, Digest: digest, Managed: true})
	}
	return plan, nil
}

func (r *bindingPlanRuntime) ApplySkills(_ context.Context, _ string, plan skill.SkillPlan) error {
	if r.rejectEnabled && plan.Enabled {
		return skill.ErrStalePlan
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.applied = append(r.applied, plan)
	return nil
}

func testSkillBundle(t *testing.T, body string) string {
	t.Helper()
	bundle := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bundle, "fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "fixture", "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestBindingKeepsPlanWhenStopErrorMentionsSkillConflict(t *testing.T) {
	rt := &bindingPlanRuntime{cliRuntimeStub: cliRuntimeStub{running: map[string]bool{}, configured: map[string]*CLIProjection{}}}
	rt.stopErr = errors.New("stop failed: skill_conflict")
	s := newTestService(t, Options{Runtime: rt})
	bundle := testSkillBundle(t, "# fixture v2\n")
	resource := record{Installation: Installation{
		InstallationID: "resource", Kind: KindCLI, Name: "Fixture",
		Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
		Status: "connected",
	}, CLI: &cliRecord{Ready: true, ConfigDir: t.TempDir(), SkillsDir: bundle}, Package: pluginPackage{CLI: &connectorcli.Spec{}}}
	plan := skill.SkillPlan{Bundle: bundle, Enabled: true, After: []skill.ManagedSkill{{Name: "fixture", Version: "v2", Digest: "v2-digest", Managed: true}}}
	binding := record{Installation: Installation{
		InstallationID: "binding", ResourceID: "resource", AgentID: "worker", Kind: KindCLI,
		Name: "Fixture", Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
	}, CLIApply: &cliBinding{Pending: true, PlannedEnabled: true, PlannedRevision: 2, Plan: &plan}}
	s.mu.Lock()
	s.entries["resource"] = &entry{record: resource}
	s.entries["binding"] = &entry{record: binding}
	s.mu.Unlock()

	if err := s.applyBinding(context.Background(), "binding"); err == nil {
		t.Fatal("stop failure was not returned")
	}
	if got := s.entries["binding"].record.CLIApply.Plan; got == nil {
		t.Fatal("stop error containing skill_conflict cleared the plan")
	}
}

func TestBindingKeepsPlanWhenConfigureErrorMentionsSkillConflict(t *testing.T) {
	rt := &bindingPlanRuntime{cliRuntimeStub: cliRuntimeStub{running: map[string]bool{}, configured: map[string]*CLIProjection{}}}
	rt.configureErr = errors.New("configure failed: skill_conflict")
	s := newTestService(t, Options{Runtime: rt})
	bundle := testSkillBundle(t, "# fixture v2\n")
	resource := record{Installation: Installation{
		InstallationID: "resource", Kind: KindCLI, Name: "Fixture",
		Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
		Status: "needs_configuration",
	}, CLI: &cliRecord{Ready: true, ConfigDir: t.TempDir(), SkillsDir: bundle}, Package: pluginPackage{CLI: &connectorcli.Spec{}}}
	binding := record{Installation: Installation{
		InstallationID: "binding", ResourceID: "resource", AgentID: "worker", Kind: KindCLI,
		Name: "Fixture", Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
	}, CLIApply: &cliBinding{Pending: true, PlannedEnabled: true, PlannedRevision: 2}}
	s.mu.Lock()
	s.entries["resource"] = &entry{record: resource}
	s.entries["binding"] = &entry{record: binding}
	s.mu.Unlock()

	if err := s.applyBinding(context.Background(), "binding"); err == nil {
		t.Fatal("configure failure was not returned")
	}
	if got := s.entries["binding"].record.CLIApply.Plan; got == nil || len(got.After) != 1 || got.After[0].Version != "v2" {
		t.Fatalf("configure error containing skill_conflict changed the plan: %+v", got)
	}
}

func TestBindingDisablesWithoutApplyingStaleEnablePlan(t *testing.T) {
	rt := &bindingPlanRuntime{cliRuntimeStub: cliRuntimeStub{running: map[string]bool{}, configured: map[string]*CLIProjection{}}, rejectEnabled: true}
	s := newTestService(t, Options{Runtime: rt})
	bundle := testSkillBundle(t, "# fixture v2\n")
	resource := record{Installation: Installation{
		InstallationID: "resource", Kind: KindCLI, Name: "Fixture",
		Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
		Status: "connected",
	}, CLI: &cliRecord{Ready: true, ConfigDir: t.TempDir(), SkillsDir: bundle}, Package: pluginPackage{CLI: &connectorcli.Spec{}}}
	oldPlan := skill.SkillPlan{Bundle: bundle, Enabled: true, After: []skill.ManagedSkill{{Name: "fixture", Version: "v2", Digest: "v2-digest", Managed: true}}}
	binding := record{Installation: Installation{
		InstallationID: "binding", ResourceID: "resource", AgentID: "worker", Kind: KindCLI,
		Name: "Fixture", Enabled: false, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
	}, CLIApply: &cliBinding{Pending: true, PlannedEnabled: true, PlannedRevision: 2, Plan: &oldPlan}}
	s.mu.Lock()
	s.entries["resource"] = &entry{record: resource}
	s.entries["binding"] = &entry{record: binding}
	s.mu.Unlock()

	if err := s.applyBinding(context.Background(), "binding"); err != nil {
		t.Fatalf("disable after a pending enable plan = %v", err)
	}
	rt.mu.Lock()
	applied := append([]skill.SkillPlan(nil), rt.applied...)
	rt.mu.Unlock()
	if len(applied) != 1 || applied[0].Enabled {
		t.Fatalf("applied plans = %+v, want only the disable plan", applied)
	}
}

func TestBindingKeepsAppliedPlanWhenRuntimeStopFails(t *testing.T) {
	rt := &bindingPlanRuntime{cliRuntimeStub: cliRuntimeStub{running: map[string]bool{}, configured: map[string]*CLIProjection{}}}
	rt.fail = "stop:worker"
	s := newTestService(t, Options{Runtime: rt})
	v2 := testSkillBundle(t, "# fixture v2\n")
	resource := record{Installation: Installation{
		InstallationID: "resource", Kind: KindCLI, Name: "Fixture",
		Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
		Status: "needs_configuration",
	}, CLI: &cliRecord{Ready: true, ConfigDir: t.TempDir(), SkillsDir: v2}, Package: pluginPackage{CLI: &connectorcli.Spec{}}}
	plan := skill.SkillPlan{Bundle: v2, Enabled: true, After: []skill.ManagedSkill{{Name: "fixture", Version: "v2", Digest: "v2-digest", Managed: true}}}
	binding := record{Installation: Installation{
		InstallationID: "binding", ResourceID: "resource", AgentID: "worker", Kind: KindCLI,
		Name: "Fixture", Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
	}, CLIApply: &cliBinding{Pending: true, PlannedEnabled: true, PlannedRevision: 2, Plan: &plan}}
	s.mu.Lock()
	s.entries["resource"] = &entry{record: resource}
	s.entries["binding"] = &entry{record: binding}
	s.mu.Unlock()

	if err := s.applyBinding(context.Background(), "binding"); err == nil {
		t.Fatal("runtime stop failure was not returned")
	}
	s.mu.Lock()
	got := s.entries["binding"].record.CLIApply.Plan
	s.mu.Unlock()
	if got == nil || len(got.After) != 1 || got.After[0].Version != "v2" {
		t.Fatalf("plan after failed runtime stop = %+v, want the applied v2 plan", got)
	}
}

func TestBindingKeepsAppliedPlanAfterConfigurationFailure(t *testing.T) {
	rt := &bindingPlanRuntime{cliRuntimeStub: cliRuntimeStub{running: map[string]bool{}, configured: map[string]*CLIProjection{}}}
	s := newTestService(t, Options{Runtime: rt})
	ctx := context.Background()
	v2 := testSkillBundle(t, "# fixture v2\n")
	v3 := testSkillBundle(t, "# fixture v3\n")

	resource := record{Installation: Installation{
		InstallationID: "resource", Kind: KindCLI, Name: "Fixture",
		Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
		Status: "needs_configuration",
	}, CLI: &cliRecord{Ready: true, ConfigDir: t.TempDir(), SkillsDir: v2}, Package: pluginPackage{CLI: &connectorcli.Spec{}}}
	binding := record{Installation: Installation{
		InstallationID: "binding", ResourceID: "resource", AgentID: "worker", Kind: KindCLI,
		Name: "Fixture", Enabled: true, ResourceEnabled: true, Revision: 2, SkillVersion: "v2",
	}, CLIApply: &cliBinding{Pending: true, PlannedEnabled: true, PlannedRevision: 2}}
	s.mu.Lock()
	s.entries["resource"] = &entry{record: resource}
	s.entries["binding"] = &entry{record: binding}
	s.mu.Unlock()

	rt.fail = "configure:worker"
	if err := s.applyBinding(ctx, "binding"); err == nil {
		t.Fatal("configuration failure was not returned")
	}
	s.mu.Lock()
	plan := s.entries["binding"].record.CLIApply.Plan
	s.mu.Unlock()
	if plan == nil || len(plan.After) != 1 || plan.After[0].Version != "v2" {
		t.Fatalf("plan after failed configuration = %+v, want the applied v2 plan", plan)
	}

	rt.fail = ""
	s.mu.Lock()
	next := s.entries["resource"].record
	next.Revision, next.SkillVersion = 3, "v3"
	next.CLI.SkillsDir = v3
	s.entries["resource"].record = next
	s.mu.Unlock()

	if err := s.applyBinding(ctx, "binding"); err != nil {
		t.Fatalf("retry after v3 = %v", err)
	}
	s.mu.Lock()
	final := s.entries["binding"].record
	s.mu.Unlock()
	if final.CLIApply == nil || final.CLIApply.Plan != nil {
		t.Fatalf("final pending plan = %+v, want cleared", final.CLIApply)
	}
	if len(final.Skills) != 1 || final.Skills[0].Version != "v3" {
		t.Fatalf("final skills = %+v, want v3", final.Skills)
	}
	if final.LastErrorCode != "" {
		t.Fatalf("final error = %s", final.LastErrorCode)
	}
	if len(rt.applied) != 3 {
		t.Fatalf("applied plans = %d, want v2, v2, v3", len(rt.applied))
	}
}
