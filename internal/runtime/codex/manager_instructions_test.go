package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	agentruntime "csgclaw/internal/runtime"
	runtimeinstructions "csgclaw/internal/runtime/instructions"
	"csgclaw/internal/skill/builtin"
	skill "csgclaw/internal/skill/state"
	templateembed "csgclaw/internal/template/embed"
)

func TestManagerInstructionSources(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", filepath.Join(os.Getenv("HOME"), "host"))
	rawTemplate := managerTemplateText(t)
	template := strings.TrimSpace(rawTemplate)
	spec := agentruntime.Spec{RuntimeID: "rt-" + agent.ManagerUserID, AgentID: agent.ManagerUserID, AgentName: agent.ManagerName}
	policy := "Synthetic managed restriction"
	seed := rawTemplate
	start := func(want int, wantProject string) agentruntime.Layout {
		t.Helper()
		rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: spec.AgentID, Name: spec.AgentName, RuntimeID: h.RuntimeID, Instructions: policy}, nil
		})
		defer rt.Close()
		// Check the actual launch environment and working directory without
		// requiring Codex. The pinned test also checks the final HTTP payload.
		manager := rt.deps.Manager.(fakeManager)
		launch := manager.start
		var assembled string
		manager.start = func(ctx context.Context, session SessionSpec) (*Session, error) {
			var home string
			for _, entry := range buildSessionEnv(session) {
				if value, ok := strings.CutPrefix(entry, "CODEX_HOME="); ok {
					home = value
				}
			}
			if home == "" || session.WorkspaceDir == "" {
				t.Fatal("missing Codex instruction roots")
			}
			base, err := os.ReadFile(filepath.Join(home, "AGENTS.md"))
			if err != nil {
				t.Fatal(err)
			}
			project, err := os.ReadFile(filepath.Join(session.WorkspaceDir, "AGENTS.md"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			assembled = joinAgentsInstructionsSections(string(base), string(project))
			return launch(ctx, session)
		}
		rt.deps.Manager = manager
		if err := rt.Provision(t.Context(), agentruntime.ProvisionRequest{AgentID: spec.AgentID, AgentName: spec.AgentName, TemplateInstructions: seed}); err != nil {
			t.Fatal(err)
		}
		if _, err := rt.New(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		if strings.Count(assembled, template) != want || strings.Count(assembled, policy) != 1 ||
			strings.Index(assembled, template) > strings.Index(assembled, policy) ||
			!strings.HasSuffix(strings.TrimSpace(assembled), strings.TrimSpace(wantProject)) {
			t.Fatal("unexpected session instruction count or order")
		}
		return rt.Layout(filepath.Join(root, spec.AgentID))
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var initial string
	for i := 0; i < 3; i++ {
		layout := start(1, "")
		home := read(layout.InstructionsPath)
		workspace, err := os.ReadFile(filepath.Join(layout.WorkspaceRoot, "AGENTS.md"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		sources := joinAgentsInstructionsSections(home, string(workspace))
		copies := strings.Count(sources, template)
		if !strings.HasPrefix(home, managerBaseStart+managerDigest(rawTemplate)+" -->\n"+rawTemplate+managerBaseEnd) || copies != 1 || workspace != nil || !strings.Contains(home, policy) {
			t.Fatal("expected one home template, managed policy and no workspace copy")
		}
		if i == 0 {
			initial = home
		} else if home != initial {
			t.Fatal("restart changed instructions")
		}
	}
	layout := start(1, "")
	project := filepath.Join(layout.WorkspaceRoot, "AGENTS.md")
	const custom = "# CSGClaw Codex Manager\nSynthetic custom restriction."
	const suffix = "Synthetic home addition."
	write(layout.InstructionsPath, initial+"\n"+suffix+"\n")
	write(project, custom+"\n")
	seed = "Changed custom template must not overwrite existing rules."
	old := policy
	policy = "Updated managed restriction"
	start(1, custom)
	home := read(layout.InstructionsPath)
	if home != strings.Replace(initial, old, policy, 1)+"\n"+suffix+"\n" {
		t.Fatal("restart changed content outside managed policy")
	}
	if read(project) != custom+"\n" {
		t.Fatal("restart changed project rules")
	}
	// Even byte equality cannot establish ownership of a legacy workspace file.
	for _, text := range []string{template + "\n", template + "\n\n" + custom + "\n"} {
		write(project, text)
		start(2, text)
		if read(project) != text || read(layout.InstructionsPath) != home {
			t.Fatal("changed unowned workspace or home instructions")
		}
	}
}

func TestManagerManagementCommandsUseCSGClaw(t *testing.T) {
	base := managerTemplateText(t)
	for _, want := range []string{"participant create --channel csgclaw --type agent --bind create --role worker", "through `csgclaw`", "/创建智能体` or `/Create Agent`", "/创建智能体团队` or `/Create Agent Team`", "/创建房间` or `/Create Room`", "--request-confirmation"} {
		if !strings.Contains(base, want) {
			t.Errorf("missing Manager routing rule %q", want)
		}
	}
	for _, retired := range []string{"agent-creator", "agent-management", "skills/"} {
		if strings.Contains(base, retired) {
			t.Errorf("obsolete Manager reference: %s", retired)
		}
	}
}

func TestManagerTemplateRelease(t *testing.T) {
	if digest := managerDigest(managerTemplateText(t)); !managerTemplateDigests[digest] {
		t.Fatalf("register shipped Manager digest %s without removing prior versions", digest)
	}
}

func TestManagerTemplateUpgrade(t *testing.T) {
	raw, err := os.ReadFile("testdata/manager-v0.12.0.md")
	if err != nil {
		t.Fatal(err)
	}
	old := string(raw)
	if managerDigest(old) != templateembed.LegacyManagerDigest || !managerTemplateDigests[managerDigest(old)] {
		t.Fatal("legacy fixture changed")
	}
	const next = "# CSGClaw Codex Manager\nUpdated synthetic base.\n"
	const addition = "\nLocal permission limit.  \r\n"
	policy := runtimeinstructions.RenderAgentsInstructionsBlock("Old restriction")
	updated := runtimeinstructions.RenderAgentsInstructionsBlock("New restriction")
	initial, ok := mergeManagerInstructions("", old, policy)
	if !ok {
		t.Fatal("fresh template not managed")
	}
	legacyCRLF := strings.ReplaceAll(old, "\n", "\r\n")
	windowsMarked := managerBaseStart + managerDigest(legacyCRLF) + " -->\n" + legacyCRLF + managerBaseEnd
	for _, prior := range []string{legacyCRLF, windowsMarked} {
		got, ok := mergeManagerInstructions(prior, strings.ReplaceAll(next, "\n", "\r\n"), updated)
		if !ok || !strings.HasPrefix(got, managerBaseStart+managerDigest(next)+" -->\n"+next+managerBaseEnd) {
			t.Fatal("failed to upgrade Windows template")
		}
		if again, ok := mergeManagerInstructions(got, next, updated); !ok || again != got {
			t.Fatal("Windows upgrade changed on restart")
		}
	}
	legacyPolicy := mergeAgentsInstructionsBlock(old, policy)
	priors := []string{initial, legacyPolicy, strings.ReplaceAll(legacyPolicy, "\n", "\r\n"), legacyCRLF + "\n" + policy}
	for _, prior := range priors {
		got, verified := mergeManagerInstructions(prior+addition, next, updated)
		if !verified || strings.Contains(got, old) || strings.Count(got, next) != 1 || !strings.Contains(got, "New restriction") || !strings.HasSuffix(got, addition) {
			t.Fatal("upgrade failed to refresh only managed sections")
		}
		if again, ok := mergeManagerInstructions(got, next, updated); !ok || again != got {
			t.Fatal("restart changed upgraded instructions")
		}
	}
	prefix := "Local rule before base.\r\n"
	for _, eol := range []string{"\n", "\r\n"} {
		prior := prefix + strings.ReplaceAll(initial, "\n", eol) + addition
		got, verified := mergeManagerInstructions(prior, next, updated)
		if !verified || !strings.HasPrefix(got, prefix+managerBaseStart) || !strings.HasSuffix(got, addition) || !strings.Contains(got, strings.ReplaceAll(next, "\n", eol)) || strings.Contains(got, managerDigest(old)) {
			t.Fatal("failed to upgrade a prefixed managed block")
		}
		if again, ok := mergeManagerInstructions(got, next, updated); !ok || again != got {
			t.Fatal("prefixed template changed on restart")
		}
	}
	unknown, _ := mergeManagerInstructions("", "Local restriction.\n", policy)
	start, end := runtimeinstructions.AgentsInstructionsBlockMarkers()
	for _, prior := range []string{
		start + addition, end + addition, unknown,
		strings.Replace(initial, managerBaseEnd, managerBaseEnd+" edited", 1),
		strings.Replace(initial, managerBaseEnd, managerBaseEnd+"\n"+managerBaseEnd, 1),
		"Quoted " + start + addition + end + "\n",
		start + " example" + addition + end + "\n",
		start + addition + end + " example\n",
		strings.Replace(initial, old, "Local edits.\n", 1),
		legacyCRLF + addition,
		old + addition,
		"# CSGClaw Codex Manager\nLocal rules.\n",
	} {
		got, verified := mergeManagerInstructions(prior, next, updated)
		prefix := prior
		if strings.HasPrefix(prior, managerBaseStart) {
			prefix, _, _ = strings.Cut(prior, start)
		}
		if verified || !strings.HasPrefix(got, prefix) || strings.Contains(got, next) || !strings.Contains(got, "New restriction") {
			t.Fatal("unverified instructions lost or duplicated")
		}
		if again, ok := mergeManagerInstructions(got, next, updated); ok || again != got {
			t.Fatal("restart changed unverified instructions")
		}
	}
}

func TestManagerInstructionSeed(t *testing.T) {
	raw := managerTemplateText(t)
	const custom = "  # CSGClaw Codex Manager\r\nLocal permission boundary.  \r\n"
	for _, tc := range []struct {
		name, id, seed, want string
	}{
		{"embedded", agent.ManagerUserID, raw, raw},
		{"trimmed", agent.ManagerUserID, strings.TrimSpace(raw), raw},
		{"extra newline", agent.ManagerUserID, raw + "\n", raw + "\n"},
		{"crlf", agent.ManagerUserID, strings.ReplaceAll(raw, "\n", "\r\n"), strings.ReplaceAll(raw, "\n", "\r\n")},
		{"custom", agent.ManagerUserID, custom, custom},
		{"alias", "u-manager", custom, custom},
		{"short", "manager", custom, custom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "AGENTS.md")
			rt := New(Dependencies{})
			defer rt.Close()
			for _, seed := range []string{tc.seed, "Replacement template"} {
				if err := rt.seedTemplateInstructions(t.Context(), tc.id, path, seed); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil || string(got) != tc.want {
					t.Fatalf("unexpected Manager seed bytes: %v", err)
				}
			}
		})
	}
}

func TestManagerConcurrentSeed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	first, second := New(Dependencies{}), New(Dependencies{})
	defer first.Close()
	defer second.Close()
	seeds := []string{"First custom seed.", "Second custom seed."}
	done := make(chan error, 2)
	for i, rt := range []*Runtime{first, second} {
		go func() { done <- rt.seedTemplateInstructions(t.Context(), agent.ManagerUserID, path, seeds[i]) }()
	}
	for range seeds {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	winner := first
	if string(raw) == seeds[1] {
		winner = second
	} else if string(raw) != seeds[0] {
		t.Fatal("partial Manager seed")
	}
	merged, _ := mergeManagerInstructions(string(raw), managerTemplateText(t), runtimeinstructions.RenderAgentsInstructionsBlock("policy"))
	if winner.recordManagerPrefix(path, merged) {
		t.Fatal("custom seed should not trigger a warning")
	}
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := winner.writeInstructions(path, []byte(merged), true); err != nil {
		t.Fatal(err)
	}
	current, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(old, current) || current.Mode().Perm() != old.Mode().Perm() {
		t.Fatal("expected atomic replacement preserving permissions")
	}
}

func TestManagerRefreshCreatesHomeAndPreservesLinkedRules(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "new", "home")
	policy := "Synthetic first policy"
	rt := New(Dependencies{ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: agent.ManagerUserID, Name: agent.ManagerName, Instructions: policy}, nil
	}})
	defer rt.Close()
	refresh := func() {
		t.Helper()
		if err := rt.refreshCodexHomeAgentsFile(t.Context(), agentruntime.Handle{}, home); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	path := filepath.Join(home, "AGENTS.md")
	target := filepath.Join(root, "custom.md")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("Synthetic user rule\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "custom.md"), path); err != nil {
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(1314))) {
			t.Skipf("symlink privilege unavailable: %v", err)
		}
		t.Fatal(err)
	}
	refresh()
	if _, err := os.Stat(filepath.Join(root, ".csgclaw-manager.lock")); err != nil {
		t.Fatalf("missing lock beside shared target: %v", err)
	}
	policy = "Synthetic second policy"
	refresh()
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("lost instruction link: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !strings.HasPrefix(string(data), "Synthetic user rule\n") || strings.Count(string(data), policy) != 1 || strings.Contains(string(data), "Synthetic first policy") {
		t.Fatalf("linked rules were not refreshed correctly: %v", err)
	}
}

func TestManagerLockDeadline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	first, second := New(Dependencies{}), New(Dependencies{})
	defer first.Close()
	defer second.Close()
	_, unlock, err := first.lockManagerInstructions(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for _, rt := range []*Runtime{first, second} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		_, release, err := rt.lockManagerInstructions(ctx, path)
		cancel()
		if release != nil {
			release()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("lock deadline: %v", err)
		}
	}
}

func TestManagerCustomSeedRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	const seed = "Local rule."
	current := mergeAgentsInstructionsBlock(seed, runtimeinstructions.RenderAgentsInstructionsBlock("policy"))
	if err := os.WriteFile(path, []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	for _, configured := range []string{seed, "Different rule."} {
		t.Run(configured, func(t *testing.T) {
			rt := New(Dependencies{})
			defer rt.Close()
			if err := rt.seedTemplateInstructions(t.Context(), agent.ManagerUserID, path, configured); err != nil {
				t.Fatal(err)
			}
			if rt.recordManagerPrefix(path, current) != (configured != seed) {
				t.Fatal("unexpected restart warning")
			}
		})
	}
}

func TestManagerWarningLimit(t *testing.T) {
	r := &Runtime{}
	for i := range managerWarningLimit + 1 {
		path := strconv.Itoa(i)
		if !r.recordManagerPrefix(path, "rule") || r.recordManagerPrefix(path, "rule") ||
			!r.recordManagerPrefix(path, "changed") || len(r.managerInstructionsWarn) > managerWarningLimit {
			t.Fatalf("incorrect warning suppression at %d", i)
		}
	}
}

func TestManagerFallbackLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	if managerLockUnsupported(managerLockBusy) || managerLockUnsupported(os.ErrPermission) {
		t.Fatal("unsafe lock fallback")
	}
	for range 2 {
		target, release, err := fallbackManagerLock(path)
		if err != nil || target != path {
			t.Fatalf("acquire: %v", err)
		}
		if _, _, err := fallbackManagerLock(path); !errors.Is(err, managerLockBusy) || !strings.Contains(err.Error(), ".csgclaw-manager.exclusive") || !strings.Contains(err.Error(), "stopping all processes") {
			t.Fatalf("second acquire: %v", err)
		}
		release()
	}
}

func TestManagerControlPlaneAvailability(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "skills")
	states := map[string]skill.State{}
	rt := New(Dependencies{ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: agent.ManagerUserID, Name: agent.ManagerName, SkillStates: states}, nil
	}})
	defer rt.Close()
	check := func(want string) {
		t.Helper()
		if err := rt.refreshCodexHomeAgentsFile(t.Context(), agentruntime.Handle{}, home); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(home, "AGENTS.md"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "Do not run its management workflows") != (want != "") || !strings.Contains(string(data), want) {
			t.Fatalf("unexpected availability policy, want %q", want)
		}
	}
	check("missing, modified or incomplete")
	if err := builtin.Sync(root); err != nil {
		t.Fatal(err)
	}
	check("")
	states["csgclaw"] = skill.State{Enabled: false}
	check("disabled or restricted")
	delete(states, "csgclaw")
	if err := rt.writeSkillStates(home, map[string]skill.State{"csgclaw": {Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	check("disabled or restricted")
	if err := rt.writeSkillStates(home, nil); err != nil {
		t.Fatal(err)
	}
	check("")
	ref := filepath.Join(root, "csgclaw", "references", "agents.md")
	if err := os.WriteFile(ref, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	check("missing, modified or incomplete")
	if raw, err := os.ReadFile(ref); err != nil || string(raw) != "custom" {
		t.Fatal("overwrote custom instructions")
	}
}

func TestManagerLegacySkillRedirect(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".codex")
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "workspace", "AGENTS.md")
	path := filepath.Join(home, "AGENTS.md")
	if err := builtin.Sync(filepath.Join(home, "skills")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(project), 0700); err != nil {
		t.Fatal(err)
	}
	var instructions string
	rt := New(Dependencies{ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: agent.ManagerUserID, Name: agent.ManagerName, Instructions: instructions}, nil
	}})
	defer rt.Close()
	check := func(want int) string {
		t.Helper()
		if err := rt.refreshCodexHomeAgentsFile(t.Context(), agentruntime.Handle{}, home); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(data), managerSkillRedirect) != want {
			t.Fatalf("expected %d redirects", want)
		}
		return string(data)
	}
	check(0)
	const rule = "My custom rule: read skills/agent-creator/SKILL.md\n"
	if err := os.WriteFile(project, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	if first := check(1); first != check(1) {
		t.Fatal("repeated refresh changed instructions")
	}
	if data, err := os.ReadFile(project); err != nil || string(data) != rule {
		t.Fatal("changed custom workspace instructions")
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	check(0)
	instructions = "Use agent-management"
	check(1)
	instructions = ""
	check(0)
	if err := os.WriteFile(path, []byte(rule), 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(check(1), rule) {
		t.Fatal("changed user home rule")
	}
}
