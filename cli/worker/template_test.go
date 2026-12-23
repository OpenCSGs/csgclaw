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
	"slices"
	"strings"
	"sync/atomic"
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

type blockIndexPublication struct {
	contract.AgentInterface
	indexPath string
}

func (a blockIndexPublication) Update(ctx context.Context, id string, req contract.AgentUpdateRequest) (contract.Agent, error) {
	agent, err := a.AgentInterface.Update(ctx, id, req)
	if err == nil {
		// Only block the final rename, after the real workspace update.
		err = os.Mkdir(a.indexPath, 0700)
	}
	return agent, err
}

func TestTemplateApply(t *testing.T) { testTemplateApply(t, false) }

func TestTemplateRecoversInterruptedPublication(t *testing.T) { testTemplateApply(t, true) }

func newTemplateExecutor(t *testing.T) (*executor, *agents.Controller, *atomic.Value) {
	t.Helper()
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
	t.Cleanup(model.Close)
	cfg := config.LLMConfig{Default: "remote.test-model", Providers: map[string]config.ProviderConfig{"remote": {BaseURL: model.URL + "/v1", APIKey: "test-key", Status: "connected", Models: []string{"test-model"}}}}
	ctl, err := agents.NewControllerWithLLM(cfg, config.ServerConfig{AdvertiseBaseURL: "http://127.0.0.1:8888"}, "", filepath.Join(root, "state.json"), runtimewiring.WithCodexRuntime(), runtimewiring.WithDSHRuntime())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ctl.Close() })
	var served atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ephemeral" {
			t.Error("missing credential")
		}
		_, _ = w.Write(served.Load().([]byte))
	}))
	t.Cleanup(srv.Close)
	x := &executor{state: root, engine: agentengine.New(ctl), model: contract.ModelSpec{Selector: "remote.test-model", ModelID: "test-model", Provider: "remote", BaseURL: model.URL + "/v1", APIProtocol: "responses"}, files: newAttachmentTransport("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/worker/connect", func() (string, error) { return "ephemeral", nil }, "test")}
	x.start = func(ctx context.Context, id string) error { _, err := ctl.Start(ctx, id); return err }
	return x, ctl, &served
}

func TestTemplateReplayAfterStartupFailure(t *testing.T) {
	x, ctl, served := newTemplateExecutor(t)
	apply := func(name string, generation int64) error {
		body, err := json.Marshal(testBundle(name))
		if err != nil {
			t.Fatal(err)
		}
		served.Store(body)
		return x.applyAssignment(t.Context(), agentSpec{ID: "managed_abc", Adapter: "codex", Name: "Example", Generation: generation, TemplateDigest: fmt.Sprintf("%x", sha256.Sum256(body))})
	}
	if err := apply("alpha", 1); err != nil {
		t.Fatal(err)
	}
	start := x.start
	x.start = func(context.Context, string) error { return fmt.Errorf("simulated startup failure") }
	if err := apply("beta", 2); err == nil || !strings.Contains(err.Error(), "could not start") {
		t.Fatalf("expected startup failure, got %v", err)
	}
	if a, ok := ctl.Agent("managed_abc"); !ok || a.AgentProfile.Env["DEMO_REGION"] != "beta" {
		t.Fatal("beta did not reach the workspace")
	}
	starts := 0
	x.start = func(ctx context.Context, id string) error { starts++; return start(ctx, id) }
	if err := apply("alpha", 1); err != nil {
		t.Fatal(err)
	}
	if a, ok := ctl.Agent("managed_abc"); !ok || a.AgentProfile.Env["DEMO_REGION"] != "alpha" || starts != 1 {
		t.Fatal("replay acknowledged alpha without restoring and starting it")
	}
	if err := apply("alpha", 1); err != nil || starts != 1 {
		t.Fatalf("successful replay should be cached: %v, starts %d", err, starts)
	}
}

func testTemplateApply(t *testing.T, interrupt bool) {
	x, ctl, served := newTemplateExecutor(t)
	root := x.state
	var err error
	spec := agentSpec{ID: "managed_abc", Adapter: "codex", Name: "Example"}
	ctx := context.Background()
	spec.Instructions = "previous inline directive"
	if err = x.apply(ctx, spec); err != nil {
		t.Fatal(err)
	}
	spec.Instructions = ""
	for _, name := range []string{"alpha", "beta"} {
		b := testBundle(name)
		if name == "alpha" {
			if interrupt {
				b.Files["instructions/notes/personal.md"] = []byte("original template copy")
			}
			b.Files["instructions/TOOLS.md"] = []byte("alpha only")
			b.Files["instructions/notes/reference.md"] = []byte("alpha reference")
		}
		if name == "beta" {
			b.Files["mcps/mcp.json"] = []byte("{}")
		}
		body, _ := json.Marshal(b)
		served.Store(body)
		spec.Generation++
		spec.TemplateDigest = fmt.Sprintf("%x", sha256.Sum256(body))
		if interrupt && name == "alpha" {
			path := filepath.Join(root, "template-"+spec.ID+".json")
			engine := x.engine
			x.engine = workerTestEngine{agents: blockIndexPublication{engine.Agents(), path}}
			if err = x.applyAssignment(ctx, spec); err == nil || x.generation != 0 || x.digest != "" {
				t.Fatal("acknowledged unpublished index")
			}
			if err = os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path + ".pending"); err != nil {
				t.Fatalf("missing recovery record: %v", err)
			}
			// A fresh executor receives beta without ever replaying alpha.
			x = &executor{state: root, engine: engine, model: x.model, files: x.files, start: x.start}
		} else {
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
					t.Errorf("stale skill at %s", base)
				}
			}
		}
	}
	path := filepath.Join(root, "template-"+spec.ID+".json")
	if _, err := os.Stat(path + ".pending"); !os.IsNotExist(err) {
		t.Fatalf("pending index after beta: %v", err)
	}
	published, err := readTemplateIndex(path)
	if err != nil || !slices.Equal(published.Skills, []string{"beta/SKILL.md"}) || !slices.Equal(published.Instructions, []string{"AGENTS.md"}) || published.Pending != nil {
		t.Fatalf("published index: %+v, %v", published, err)
	}
	served.Store([]byte("{}"))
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

func TestTemplateJournalRetainsSkippedGenerations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.json")
	before := templateFileIndex{Skills: []string{"prev/SKILL.md"}}
	if err := writeTemplateIndex(path, before); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []string{"alpha", "alpha", "beta"} {
		prior, err := previousTemplateIndex(path)
		if err != nil {
			t.Fatal(err)
		}
		next := templateFileIndex{Instructions: []string{"TOOLS.md", revision + ".md"}}
		files := map[string][]byte{"instructions/TOOLS.md": []byte(revision), "instructions/" + revision + ".md": []byte("text")}
		if err := writeTemplateIndex(path+".pending", prior.prepare(next, files)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got, err := previousTemplateIndex(path)
	if err != nil || !slices.Equal(got.Skills, before.Skills) || !slices.Equal(got.Instructions, []string{"TOOLS.md", "alpha.md", "beta.md"}) || len(got.Pending["instructions/TOOLS.md"]) != 2 {
		t.Fatalf("recovered index: %+v, %v", got, err)
	}
}

func TestPendingTemplateBlocksInlineAcknowledgement(t *testing.T) {
	s := executor{state: t.TempDir(), assigned: "agent_1", adapter: "codex", generation: 1}
	if err := writeTemplateIndex(s.templateIndexPath(s.assigned)+".pending", templateFileIndex{Instructions: []string{"TOOLS.md"}}); err != nil {
		t.Fatal(err)
	}
	for _, generation := range []int64{1, 3} {
		if err := s.applyAssignment(t.Context(), agentSpec{ID: s.assigned, Adapter: s.adapter, Generation: generation}); err == nil {
			t.Fatal("acknowledged an unreconciled template")
		}
	}
}
