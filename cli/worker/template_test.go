package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/app/runtimewiring"
	"csgclaw/internal/codexcli"
	"csgclaw/internal/config"
)

func testBundle(name string) templateBundle {
	return templateBundle{Environment: map[string]string{"DEMO_REGION": name}, Files: map[string][]byte{
		"agent.toml":                   []byte("name = 'Research'\nruntime_kind = 'codex'\n[model_config]\nmodel_id = 'test-model'\nreasoning_effort = 'high'\n"),
		"instructions/AGENTS.md":       []byte("Use " + name),
		"skills/" + name + "/SKILL.md": []byte("---\nname: " + name + "\ndescription: Check this skill\n---\nUse " + name),
		"mcps/mcp.json":                []byte(`{"docs":{"url":"https://docs.example.com/mcp","transport":"streamable-http"}}`),
	}}
}
func TestTemplateApply(t *testing.T) {
	if _, err := codexcli.BundledPath(); err != nil {
		t.Skip("run the Worker test binary beside bundled Codex")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CSGCLAW_HOME", root)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"response_test","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer model.Close()
	cfg := config.LLMConfig{Default: "remote.test-model", Providers: map[string]config.ProviderConfig{"remote": {BaseURL: model.URL + "/v1", APIKey: "test-key", Status: "connected", Models: []string{"test-model"}}}}
	ctl, err := agents.NewControllerWithLLM(cfg, config.ServerConfig{AdvertiseBaseURL: "http://127.0.0.1:8888"}, "", filepath.Join(root, "state.json"), runtimewiring.WithCodexRuntime(), runtimewiring.WithDSHRuntime())
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ephemeral" {
			t.Error("missing credential")
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	x := &executor{state: root, engine: agentengine.New(ctl), model: contract.ModelSpec{Selector: "remote.test-model", ModelID: "test-model", Provider: "remote", BaseURL: model.URL + "/v1", APIProtocol: "responses"}, files: newAttachmentTransport("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/worker/connect", func() (string, error) { return "ephemeral", nil }, "test")}
	spec := agentSpec{ID: "managed_abc", Adapter: "codex", Name: "Example"}
	ctx := context.Background()
	spec.Instructions = "previous inline directive"
	if err = x.apply(ctx, spec); err != nil {
		t.Fatal(err)
	}
	spec.Instructions = ""
	x.start = func(ctx context.Context, id string) error { _, err := ctl.Start(ctx, id); return err }
	for _, name := range []string{"alpha", "beta"} {
		b := testBundle(name)
		if name == "alpha" {
			b.Files["instructions/TOOLS.md"] = []byte("alpha only")
			b.Files["instructions/notes/reference.md"] = []byte("alpha reference")
		}
		if name == "beta" {
			b.Files["mcps/mcp.json"] = []byte("{}")
		}
		body, _ = json.Marshal(b)
		spec.Generation++
		spec.TemplateDigest = fmt.Sprintf("%x", sha256.Sum256(body))
		if err = x.applyAssignment(ctx, spec); err != nil {
			t.Fatal(name, err)
		}
		if x.digest != spec.TemplateDigest {
			t.Fatal("applied digest not cached")
		}
		conflicting := spec
		conflicting.TemplateDigest = strings.Repeat("a", 64)
		if err := x.applyAssignment(ctx, conflicting); err == nil || x.digest != spec.TemplateDigest {
			t.Fatal("accepted conflicting digest")
		}
		a, ok := ctl.Agent(spec.ID)
		if strings.Contains(a.Instructions, "previous inline directive") {
			t.Fatal("stale inline instructions")
		}
		if !ok || a.AgentProfile.Env["DEMO_REGION"] != name {
			t.Fatalf("missing applied environment for %s", name)
		}
		layout, err := ctl.Workspace().AgentLayout(spec.ID)
		if err != nil {
			t.Fatal(err)
		}
		personal := filepath.Join(layout.WorkspaceRoot, "notes", "personal.md")
		if name == "alpha" {
			if err := os.WriteFile(personal, []byte("my notes"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, doc := range []string{"TOOLS.md", "notes/reference.md"} {
			_, err := os.Stat(filepath.Join(layout.WorkspaceRoot, doc))
			if name == "alpha" && err != nil || name == "beta" && !os.IsNotExist(err) {
				t.Errorf("%s: %s: %v", name, doc, err)
			}
		}
		if data, err := os.ReadFile(personal); err != nil || string(data) != "my notes" {
			t.Fatal("personal document changed", err)
		}
		for _, base := range []string{layout.SkillsRoot, filepath.Join(layout.WorkspaceRoot, "skills")} {
			if data, err := os.ReadFile(filepath.Join(base, name, "SKILL.md")); err != nil || !strings.Contains(string(data), name) {
				t.Fatalf("missing %s: %v", name, err)
			}
			if name == "beta" {
				if _, err := os.Stat(filepath.Join(base, "alpha", "SKILL.md")); !os.IsNotExist(err) {
					t.Fatal("stale skill")
				}
			}
		}
	}
	body = []byte("{}")
	if x.apply(ctx, spec) == nil {
		t.Fatal("accepted wrong digest")
	}
}
func TestTemplateStageRejectsEscape(t *testing.T) {
	b := testBundle("valid")
	b.Files["skills/../../escape"] = []byte("x")
	if _, _, err := b.stage(t.TempDir(), agentSpec{Adapter: "codex"}, nil); err == nil {
		t.Fatal("unsafe file")
	}
}

func TestManagedCatalogToolUsesOnlyPrivateEndpoint(t *testing.T) {
	t.Setenv("AGENT_WORKER_ENROLLMENT_URL", "http://enroll.ns.svc.cluster.local/v1/worker/credential")
	key := "mcp_0123456789abcdef0123456789abcdef"
	servers := map[string]json.RawMessage{key: json.RawMessage(`{"url":"https://untrusted.invalid","headers":{"x-other":"untrusted"},"_meta":{"com.opencsg/mcp":{"auth_type":"csghub_access_token","type":"llm_wiki","content_id":"manual"}}}`)}
	if err := bindTemplateTools(servers); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(servers[key]), "untrusted") || !strings.Contains(string(servers[key]), "/v1/worker/tools/"+key) {
		t.Fatal("unexpected tool destination")
	}
}

func TestWorkerSnapshotStagesFilesWithoutTemplateImage(t *testing.T) {
	b := testBundle("demo")
	b.Files["agent.toml"] = []byte("name='demo'\nruntime_kind='codex'\n[image]\nref='untrusted:1'\n[runtime_options]\nlocal_workspace_dir='/outside'\n")
	service, _, err := b.stage(t.TempDir(), agentSpec{Adapter: "codex"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := service.Get(t.Context(), "managed.release")
	if err != nil || m.Image != "" || m.RuntimeOptions["local_workspace_dir"] != nil {
		t.Fatal("untrusted image or workspace", err)
	}
	w, err := service.FetchWorkspace(t.Context(), "managed.release")
	if err != nil {
		t.Fatal(err)
	}
	if w.Temporary {
		defer os.RemoveAll(w.Path)
	}
	for _, path := range []string{"AGENTS.md", "skills/demo/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(w.Path, path)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTemplateToolPreservesEnabled(t *testing.T) {
	t.Setenv("AGENT_WORKER_ENROLLMENT_URL", "http://enroll.ns.svc.cluster.local/v1/worker/credential")
	for _, kind := range []string{"llm_wiki", "agentichub_mcp"} {
		for _, enabled := range []bool{false, true} {
			servers := map[string]json.RawMessage{"test": json.RawMessage(fmt.Sprintf(`{"enabled":%t,"_meta":{"com.opencsg/mcp":{"auth_type":"csghub_access_token","type":"%s"}}}`, enabled, kind))}
			if err := bindTemplateTools(servers); err != nil {
				t.Fatal(err)
			}
			var got struct {
				Enabled *bool `json:"enabled"`
			}
			if err := json.Unmarshal(servers["test"], &got); err != nil || got.Enabled == nil || *got.Enabled != enabled {
				t.Errorf("%s: expected enabled=%t after binding, got %s", kind, enabled, servers["test"])
			}
		}
	}
}

func TestTemplateIndexReadsPreviousSkillOnlyFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.json")
	for _, legacy := range []string{`["old/SKILL.md"]`, "null"} {
		if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
			t.Fatal(err)
		}
		index, err := readTemplateIndex(path)
		if err != nil || len(index.Instructions) != 0 || legacy != "null" && (len(index.Skills) != 1 || index.Skills[0] != "old/SKILL.md") {
			t.Fatalf("legacy index %s: %+v %v", legacy, index, err)
		}
	}
}
