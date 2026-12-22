package template

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/runtime"
)

func TestLoadManifestImageEnv(t *testing.T) {
	registryRoot := t.TempDir()
	manifestPath := filepath.Join(registryRoot, "templates", "gitlab-assistant", "agent.toml")
	if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	manifest := `
name = "gitlab-assistant"
description = "GitLab assistant"
role = "manager"
runtime_kind = "codex"

[image]
ref = "codex:test"
digest = "sha256:legacy"
platforms = ["linux/amd64"]

[[image.env]]
name = "GITLAB_TOKEN"
required = true
secret = true

[[image.env]]
name = "GITLAB_URL"
default = "https://gitlab.example.com"
description = "legacy description"
choices = ["https://gitlab.example.com"]
pattern = "^https://"
example = "https://gitlab.example.com"
placeholder = "https://gitlab.example.com"
`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	store := NewLocalStore(registryRoot)
	got, err := store.Get(t.Context(), "gitlab-assistant")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.RuntimeKind != runtime.NameCodex {
		t.Fatalf("RuntimeKind = %q, want %q", got.RuntimeKind, runtime.NameCodex)
	}
	if got.Role != TemplateRoleWorker {
		t.Fatalf("Role = %q, want legacy manifest role ignored and worker derived", got.Role)
	}
	if got.Image != "codex:test" {
		t.Fatalf("Image = %q, want codex:test", got.Image)
	}
	if len(got.ImageEnv) != 2 {
		t.Fatalf("ImageEnv = %#v, want 2 entries", got.ImageEnv)
	}
	if got.ImageEnv[0].Name != "GITLAB_TOKEN" || !got.ImageEnv[0].Required || !got.ImageEnv[0].Secret {
		t.Fatalf("ImageEnv[0] = %#v, want GITLAB_TOKEN required secret", got.ImageEnv[0])
	}
	if got.ImageEnv[1].Name != "GITLAB_URL" || got.ImageEnv[1].Default != "https://gitlab.example.com" {
		t.Fatalf("ImageEnv[1] = %#v, want GITLAB_URL default url", got.ImageEnv[1])
	}
}

func TestValidateImageEnvRejectsSecretDefault(t *testing.T) {
	err := validateImageEnvContracts([]templateImageEnvItem{
		{Name: "API_KEY", Secret: true, Default: "secret"},
	})
	if err == nil {
		t.Fatal("validateImageEnvContracts() error = nil, want secret default rejection")
	}
}

func TestValidatePublishTemplateName(t *testing.T) {
	for _, name := range []string{"ReviewBot", "review_bot_2", "review-bot", "A1", strings.Repeat("a", 32)} {
		if err := ValidatePublishTemplateName(name); err != nil {
			t.Errorf("ValidatePublishTemplateName(%q) error = %v", name, err)
		}
	}
	for _, name := range []string{"", "2review", "中文模板", "review bot", strings.Repeat("a", 33)} {
		if err := ValidatePublishTemplateName(name); err == nil {
			t.Errorf("ValidatePublishTemplateName(%q) error = nil, want rejection", name)
		}
	}
}

func TestNormalizeTemplateRuntimeOptions(t *testing.T) {
	got, err := normalizeTemplateRuntimeOptions(runtime.KindCodex, map[string]any{
		"execution_mode": " READ_ONLY ",
		"memory_mode":    " DISABLED ",
	})
	if err != nil {
		t.Fatalf("normalizeTemplateRuntimeOptions() error = %v", err)
	}
	if got["execution_mode"] != "read_only" {
		t.Fatalf("execution_mode = %v, want read_only", got["execution_mode"])
	}
	if got["memory_mode"] != "disabled" {
		t.Fatalf("memory_mode = %v, want disabled", got["memory_mode"])
	}
	dshOptions, err := normalizeTemplateRuntimeOptions(runtime.KindDSH, map[string]any{
		"permission_mode": " READ-ONLY ",
	})
	if err != nil {
		t.Fatalf("normalizeTemplateRuntimeOptions(DSH) error = %v", err)
	}
	if dshOptions["permission_mode"] != "read-only" {
		t.Fatalf("permission_mode = %v, want read-only", dshOptions["permission_mode"])
	}

	for name, test := range map[string]struct {
		runtimeKind string
		options     map[string]any
	}{
		"non codex":      {runtimeKind: runtime.NameDSH, options: map[string]any{"execution_mode": "read_only"}},
		"unknown option": {runtimeKind: runtime.KindCodex, options: map[string]any{"other_option": true}},
		"invalid mode":   {runtimeKind: runtime.KindCodex, options: map[string]any{"execution_mode": "unsafe"}},
		"invalid memory": {runtimeKind: runtime.KindCodex, options: map[string]any{"memory_mode": "sometimes"}},
		"memory type":    {runtimeKind: runtime.KindCodex, options: map[string]any{"memory_mode": true}},
		"DSH unknown":    {runtimeKind: runtime.KindDSH, options: map[string]any{"executable_path": "/tmp/dsh"}},
		"DSH invalid":    {runtimeKind: runtime.KindDSH, options: map[string]any{"permission_mode": "auto"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := normalizeTemplateRuntimeOptions(test.runtimeKind, test.options); err == nil {
				t.Fatal("normalizeTemplateRuntimeOptions() error = nil, want rejection")
			}
		})
	}
}

func TestTemplateWorkspaceDefault(t *testing.T) {
	dir := t.TempDir()
	for _, kind := range []string{runtime.KindCodex, runtime.KindDSH} {
		for _, test := range []struct {
			name    string
			options map[string]any
			want    string
			wantErr bool
		}{
			{name: "legacy"},
			{name: "absolute", options: map[string]any{LocalWorkspaceDirOption: " " + dir + " "}, want: dir},
			{name: "empty", options: map[string]any{LocalWorkspaceDirOption: ""}},
			{name: "NUL", options: map[string]any{LocalWorkspaceDirOption: "invalid\x00path"}, wantErr: true},
			{name: "type", options: map[string]any{LocalWorkspaceDirOption: true}, wantErr: true},
		} {
			t.Run(kind+"/"+test.name, func(t *testing.T) {
				options, err := normalizeTemplateRuntimeOptions(kind, test.options)
				if (err != nil) != test.wantErr {
					t.Fatalf("options = %v, error = %v", options, err)
				}
				value, exists := options[LocalWorkspaceDirOption]
				if exists != (test.want != "") || exists && value != test.want {
					t.Fatalf("options = %v, want workspace %q", options, test.want)
				}
				if len(options) > 1 {
					t.Fatalf("workspace introduced unrelated runtime defaults: %v", options)
				}
			})
		}
	}
}
