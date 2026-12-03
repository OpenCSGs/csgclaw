//go:build windows

package discovery

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func createJunction(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("mklink /J %q -> %q failed: %v (%s)", link, target, err, string(out))
	}
}

func TestScanFollowsWindowsJunctionSkillsAndAncestorJunctions(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	targets := filepath.Join(base, "targets")

	// First-level junction under .agents\skills pointing to a skill directory.
	junctionTarget := filepath.Join(targets, "linked-skill")
	definition(t, junctionTarget, "linked-skill", "1.2.0", "linked via junction")
	agentsSkills := filepath.Join(home, ".agents", "skills")
	createJunction(t, filepath.Join(agentsSkills, "linked-skill"), junctionTarget)

	// Same skill also linked via junction in .claude\skills should deduplicate to the same canonical target.
	claudeSkills := filepath.Join(home, ".claude", "skills")
	createJunction(t, filepath.Join(claudeSkills, "linked-skill"), junctionTarget)

	// First-level junction to a folder WITHOUT SKILL.md must not be traversed recursively.
	nonSkillTarget := filepath.Join(targets, "category")
	definition(t, filepath.Join(nonSkillTarget, "nested-hidden"), "nested-hidden", "1.0.0", "must not be walked")
	createJunction(t, filepath.Join(agentsSkills, "category-link"), nonSkillTarget)

	// Nested junction below depth 0 must not be followed.
	nestedTarget := filepath.Join(targets, "deep-linked")
	definition(t, nestedTarget, "deep-linked", "1.0.0", "must not be followed at depth 1")
	createJunction(t, filepath.Join(agentsSkills, "group", "deep-linked"), nestedTarget)

	canonicalTarget, err := CanonicalPath(junctionTarget)
	if err != nil {
		t.Fatalf("CanonicalPath(%q): %v", junctionTarget, err)
	}

	items := Scan([]Source{
		{Tool: "Agents", Path: agentsSkills},
		{Tool: "Claude Code", Path: claudeSkills},
	})
	if len(items) != 1 {
		t.Fatalf("expected 1 discovered skill, got %+v", items)
	}
	if items[0].Name != "linked-skill" || items[0].Path != canonicalTarget {
		t.Fatalf("unexpected skill: got name=%q path=%q want path=%q", items[0].Name, items[0].Path, canonicalTarget)
	}
	if len(items[0].Sources) != 2 {
		t.Fatalf("expected 2 sources for deduplicated junction skill, got %+v", items[0].Sources)
	}
	if data, err := fs.ReadFile(BoundedFS(items[0].Path), "SKILL.md"); err != nil || len(data) == 0 {
		t.Fatalf("BoundedFS failed on canonical junction target: len=%d err=%v", len(data), err)
	}

	// Ancestor directory (.agents) itself is a junction.
	home2 := filepath.Join(base, "home2")
	dotAgentsTarget := filepath.Join(targets, "dot-agents")
	ancestorSkill := filepath.Join(dotAgentsTarget, "skills", "under-junction-root")
	definition(t, ancestorSkill, "under-junction-root", "1.0.0", "under junction .agents")
	createJunction(t, filepath.Join(home2, ".agents"), dotAgentsTarget)

	canonicalAncestorSkill, err := CanonicalPath(ancestorSkill)
	if err != nil {
		t.Fatalf("CanonicalPath(%q): %v", ancestorSkill, err)
	}
	items2 := Scan([]Source{{Tool: "Agents", Path: filepath.Join(home2, ".agents", "skills")}})
	if len(items2) != 1 || items2[0].Name != "under-junction-root" || items2[0].Path != canonicalAncestorSkill {
		t.Fatalf("ancestor junction scan got %+v, want path=%q", items2, canonicalAncestorSkill)
	}
}
