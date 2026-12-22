package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	templateembed "csgclaw/internal/template/embed"
)

func TestEmbeddedCodexInstructions(t *testing.T) {
	for _, root := range []string{templateembed.CodexManagerRoot, templateembed.CodexWorkerRoot} {
		t.Run(root, func(t *testing.T) {
			dst := t.TempDir()
			path := filepath.Join(dst, "AGENTS.md")
			if err := EnsureEmbeddedWorkspace(t.Context(), root, dst); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if root == templateembed.CodexManagerRoot {
				if !os.IsNotExist(err) {
					t.Fatalf("expected no Manager workspace instructions, got %v", err)
				}
				if _, err := os.Stat(filepath.Join(dst, "skills", "feishu", "SKILL.md")); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				want, err := fs.ReadFile(templateembed.FS(), root+"/instructions/AGENTS.md")
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != string(want) {
					t.Fatal("worker instructions changed")
				}
			}
			const custom = "# CSGClaw Codex Manager\nKeep local permission limits.\n"
			overlay := fstest.MapFS{"AGENTS.md": {Data: []byte(custom)}}
			if err := OverlayWorkspaceSubtree(overlay, ".", dst); err != nil {
				t.Fatal(err)
			}
			if err := EnsureEmbeddedWorkspace(t.Context(), root, dst); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != custom {
				t.Fatalf("project overlay not preserved: %v", err)
			}
		})
	}
}

func TestManagerEmbeddedOverlay(t *testing.T) {
	dst := t.TempDir()
	root := templateembed.CodexManagerRoot + "/instructions"
	entries, err := fs.ReadDir(templateembed.FS(), root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "AGENTS.md" {
		t.Fatalf("review Manager home seeding for changed instruction files: %v %v", entries, err)
	}
	path := filepath.Join(dst, "AGENTS.md")
	const custom = "Keep local restrictions.\n"
	overlay := fstest.MapFS{root + "/AGENTS.md": {Data: []byte(custom)}}
	if err := OverlayWorkspaceSubtree(overlay, root, dst); err != nil {
		t.Fatal(err)
	}
	wrapped := struct{ fs.FS }{templateembed.FS()}
	if err := copyWorkspaceFS(wrapped, root, dst, "embedded instructions", seedManagerInstructions); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	if err := copyWorkspaceFS(wrapped, root, empty, "embedded instructions", seedManagerInstructions); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(empty, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("wrapped source seeded duplicate: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != custom {
		t.Fatalf("embedded overlay replaced project rules: %v", err)
	}
}

func TestLegacyManagerCopy(t *testing.T) {
	raw, err := os.ReadFile("../codex/testdata/manager-v0.12.0.md")
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	path := filepath.Join(dst, "AGENTS.md")
	for _, tc := range []struct {
		text  string
		match bool
	}{
		{string(raw), true},
		{string(raw) + "additional rule", false},
		{string(raw[:len(raw)-1]) + " ", false},
		{"# CSGClaw Codex Manager\nProject restriction", false},
		{string(raw), true},
	} {
		if err := os.WriteFile(path, []byte(tc.text), 0600); err != nil {
			t.Fatal(err)
		}
		if warnLegacyManagerCopy(path) != tc.match || warnLegacyManagerCopy(path) {
			t.Fatal("incorrect legacy duplicate detection")
		}
	}
}

func TestManagedInstructionsStayWithdrawn(t *testing.T) {
	for _, root := range []string{templateembed.CodexWorkerRoot, templateembed.DSHWorkerRoot} {
		t.Run(root, func(t *testing.T) {
			dst := t.TempDir()
			if err := EnsureEmbeddedWorkspace(t.Context(), root, dst); err != nil {
				t.Fatal(err)
			}
			doc := filepath.Join(dst, "TOOLS.md")
			if err := os.Remove(doc); err != nil {
				t.Fatal(err)
			}
			if err := EnsureEmbeddedWorkspace(WithManagedInstructions(t.Context()), root, dst); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(doc); !os.IsNotExist(err) {
				t.Fatalf("withdrawn instructions reseeded: %v", err)
			}
		})
	}
}
