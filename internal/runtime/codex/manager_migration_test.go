package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	runtimeinstructions "csgclaw/internal/runtime/instructions"
)

func TestManagerMigration(t *testing.T) {
	raw, err := os.ReadFile("testdata/manager-v0.12.0.md")
	if err != nil {
		t.Fatal(err)
	}
	base := managerTemplateText(t)
	managed, _ := mergeManagerInstructions("", base, runtimeinstructions.RenderAgentsInstructionsBlock("Synthetic restriction"))
	const rule = "# CSGClaw Codex Manager\nLocal rule\n"
	for _, tc := range []struct {
		name, home, project string
		success             bool
	}{
		{"verified", managed + rule, string(raw), true},
		{"unmarked", base, string(raw), false},
		{"edited", strings.Replace(managed, base, rule, 1), string(raw), false},
		{"custom", rule, string(raw), false},
		{"addition", managed, string(raw) + rule, false},
		{"same title", managed, rule, false},
		{"duplicate markers", managerBaseEnd + "\n" + managed, string(raw), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			layout := (&Runtime{}).Layout(root)
			project := filepath.Join(layout.WorkspaceRoot, "AGENTS.md")
			backup := filepath.Join(filepath.Dir(layout.WorkspaceRoot), "manager-v0.12.0.md.bak")
			write := func(path, text string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(path, want string) {
				t.Helper()
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("unexpected contents at %s (%v)", path, err)
				}
			}
			write(layout.InstructionsPath, tc.home)
			write(project, tc.project)
			move := func(restore bool) error {
				_, err := MoveLegacyManagerInstructions(t.Context(), root, restore)
				return err
			}
			if !tc.success {
				if move(false) == nil {
					t.Fatal("migrated unverified file")
				}
				if _, err := os.Lstat(backup); !os.IsNotExist(err) {
					t.Fatal("unexpected backup")
				}
			} else {
				state := filepath.Join(filepath.Dir(backup), runtimeFileName)
				for _, data := range []string{fmt.Sprintf(`{"pid":%d}`, os.Getpid()), "invalid"} {
					write(state, data)
					if move(false) == nil {
						t.Fatal("migrated while running or status unknown")
					}
					check(project, tc.project)
				}
				if err := os.Remove(state); err != nil {
					t.Fatal(err)
				}
				write(backup, rule)
				if move(false) == nil {
					t.Fatal("overwrote backup")
				}
				check(backup, rule)
				check(project, tc.project)
				if err := os.Remove(backup); err != nil {
					t.Fatal(err)
				}
				if err := move(false); err != nil {
					t.Fatal(err)
				}
				check(backup, tc.project)
				if _, err := os.Lstat(project); !os.IsNotExist(err) {
					t.Fatal("workspace copy remains")
				}
				write(project, rule)
				if move(true) == nil {
					t.Fatal("overwrote new rules")
				}
				check(project, rule)
				if err := os.Remove(project); err != nil {
					t.Fatal(err)
				}
				if err := move(true); err != nil {
					t.Fatal(err)
				}
			}
			check(project, tc.project)
			check(layout.InstructionsPath, tc.home)
		})
	}
}
