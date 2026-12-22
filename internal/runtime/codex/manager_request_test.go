package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tiktoken-go/tokenizer"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/modelcap"
	agentruntime "csgclaw/internal/runtime"
	runtimeinstructions "csgclaw/internal/runtime/instructions"
	templateembed "csgclaw/internal/template/embed"
)

func managerTemplateText(t *testing.T) string {
	t.Helper()
	raw, err := fs.ReadFile(templateembed.FS(), templateembed.CodexManagerRoot+"/instructions/AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func checkManagerTokenizer(t *testing.T) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-m", "github.com/tiktoken-go/tokenizer")
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	output, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(output)) != "github.com/tiktoken-go/tokenizer v0.8.1" {
		t.Fatalf("expected tokenizer v0.8.1 without replacement, got %q (%v)", output, err)
	}
	t.Log("tokenizer v0.8.1 o200k_base")
}

func TestManagerInstructionRequest(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile("../../../scripts/codex-cli-version.txt")
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.CommandContext(t.Context(), binary, "--version").Output()
	if err != nil || strings.TrimSpace(string(output)) != "codex-cli "+strings.TrimSpace(string(version)) {
		t.Fatalf("expected pinned Codex %s, got %q (%v)", strings.TrimSpace(string(version)), output, err)
	}
	t.Logf("request verification with %s", strings.TrimSpace(string(output)))
	rawTemplate := managerTemplateText(t)
	legacy, err := os.ReadFile("testdata/manager-v0.12.0.md")
	if err != nil {
		t.Fatal(err)
	}
	template := strings.TrimSpace(rawTemplate)
	const prompt = "Reply OK to synthetic request."
	const policy = "Synthetic managed restriction"
	const projectRule = "# CSGClaw Codex Manager\nSynthetic project restriction."
	checkManagerTokenizer(t)
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatal(err)
	}
	workerRaw, err := fs.ReadFile(templateembed.FS(), templateembed.CodexWorkerRoot+"/instructions/AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	const addition = "Synthetic additional home restriction."
	const customHome = "# CSGClaw Codex Manager\nOnly read synthetic files."
	type scenario struct {
		name, workspace  string
		copies, restarts int
	}
	capture := func(t *testing.T, root string, sc scenario) {
		t.Helper()
		buildEnv := os.Environ()
		t.Setenv("HOME", root)
		t.Setenv("CODEX_HOME", filepath.Join(root, "host"))

		var captured atomic.Bool
		endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/responses" {
				http.NotFound(w, r)
				return
			}
			var payload struct {
				Tools        json.RawMessage
				Instructions string
				Input        []struct{ Content []struct{ Text string } }
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				http.Error(w, "invalid request", 400)
				return
			}
			parts := []string{payload.Instructions}
			for _, item := range payload.Input {
				for _, part := range item.Content {
					parts = append(parts, part.Text)
				}
			}
			text := strings.Join(parts, "\n")
			if strings.Contains(text, prompt) && captured.CompareAndSwap(false, true) {
				count := strings.Count(text, template)
				if sc.name == "restore" || sc.name == "migrate" {
					if strings.Contains(text, strings.TrimSpace(string(legacy))) != (sc.name == "restore") {
						t.Error("unexpected legacy Manager workspace instructions")
					}
				}
				tokens, err := codec.Count(text)
				if err != nil {
					t.Error(err)
				}
				t.Logf("outbound text: copies=%d, tokens (o200k_base)=%d", count, tokens)
				t.Logf("tool set sha256=%x", sha256.Sum256(payload.Tools))

				if count != sc.copies || strings.Count(text, policy) != 1 || strings.Index(text, template) > strings.Index(text, policy) {
					t.Error("missing or duplicated Manager instructions or reordered policy")
				}
				if sc.name == "migrate" || sc.name == "restore" {
					if strings.Count(text, addition) != 1 || strings.Index(text, addition) < strings.Index(text, policy) {
						t.Error("lost or reordered home addition")
					}
				}
				if sc.name == "worker" {
					worker := strings.TrimSpace(string(workerRaw))
					if strings.Count(text, worker) != 1 || strings.Index(text, worker) < strings.Index(text, policy) {
						t.Error("missing or reordered worker rules")
					}
				}
				if sc.name == "custom-home" {
					if strings.Count(text, customHome) != 1 || strings.Index(text, customHome) > strings.Index(text, policy) {
						t.Error("missing or reordered custom Manager home rules")
					}
				}
				if strings.Contains(sc.workspace, projectRule) && (strings.Count(text, projectRule) != 1 || strings.Count(text, addition) != 1 || strings.Index(text, addition) < strings.Index(text, policy) || strings.Index(text, projectRule) < strings.Index(text, addition)) {
					t.Error("missing or reordered project rule")
				}
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"type":"response.created","response":{"id":"test"}}

data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","id":"answer","content":[{"type":"output_text","text":"OK"}]}}

data: {"type":"response.completed","response":{"id":"test","usage":{"input_tokens":100,"output_tokens":1,"total_tokens":101}}}

`)
		}))
		defer endpoint.Close()
		profile := agentruntime.Profile{Provider: "api", ModelID: "fixture-manager", BaseURL: endpoint.URL + "/v1", APIKey: "fixture", ModelMetadata: modelcap.Resolved{ContextWindow: 32768, ContextSource: "provider"}}
		spec := agentruntime.Spec{RuntimeID: "rt-" + agent.ManagerUserID, AgentID: agent.ManagerUserID, AgentName: agent.ManagerName, Profile: profile}
		if sc.name == "worker" {
			spec.AgentID, spec.AgentName, spec.RuntimeID = "agent-worker", "worker", "rt-agent-worker"
		}
		home := filepath.Join(root, spec.AgentID)
		deps := Dependencies{
			BinaryProvider: fakeBinaryProvider{path: binary}, EventSink: NewEventSink(),
			AgentHome: func(string) (string, error) { return home, nil },
			ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
				return AgentRef{ID: spec.AgentID, Name: spec.AgentName, RuntimeID: h.RuntimeID, Profile: profile, Instructions: policy}, nil
			},
		}
		rt := New(deps)
		defer rt.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if strings.Contains(sc.workspace, projectRule) || sc.name == "migrate" || sc.name == "restore" {
			path := rt.Layout(home).InstructionsPath
			// Exercise an unmarked legacy home, including a user suffix, even
			// when running just this subtest.
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				t.Fatal(err)
			}
			current := mergeAgentsInstructionsBlock(rawTemplate, runtimeinstructions.RenderAgentsInstructionsBlock(policy))
			if sc.name == "custom-home" {
				current = mergeAgentsInstructionsBlock(customHome, runtimeinstructions.RenderAgentsInstructionsBlock(policy))
			}
			if err := os.WriteFile(path, []byte(current+"\n"+addition+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if sc.workspace != "" {
			if err := os.MkdirAll(rt.Layout(home).WorkspaceRoot, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(rt.Layout(home).WorkspaceRoot, "AGENTS.md"), []byte(sc.workspace), 0600); err != nil {
				t.Fatal(err)
			}
		}
		seed := rawTemplate
		if sc.name == "worker" {
			seed = ""
		}
		start := func(runtime *Runtime) agentruntime.Handle {
			t.Helper()
			if err := runtime.Provision(ctx, agentruntime.ProvisionRequest{AgentID: spec.AgentID, AgentName: spec.AgentName, Profile: profile, TemplateInstructions: seed}); err != nil {
				t.Fatal(err)
			}
			handle, err := runtime.New(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			return handle
		}
		for range sc.restarts {
			previous := New(deps)
			start(previous)
			if err := previous.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if sc.name == "migrate" || sc.name == "restore" {
			run := func(action string) {
				t.Helper()
				cmd := exec.CommandContext(ctx, "go", "run", "../../../cmd/csgclaw", "manager-rules", action, home)
				cmd.Env = buildEnv
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v: %s", action, err, out)
				}
			}
			run("confirm-platform-copy")
			if sc.name == "restore" {
				run("restore")
			}
		}
		handle := start(rt)
		thread, err := rt.EnsureEngineSession(ctx, handle.RuntimeID, "room:sample")
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.Prompt(ctx, handle.RuntimeID, thread, prompt); err != nil {
			t.Fatal(err)
		}
		if !captured.Load() {
			t.Fatal("missing outbound request")
		}
	}
	// The comparison script runs this same test over two separate source trees.
	if root := os.Getenv("CSGCLAW_COMPARE_MANAGER_ROOT"); root != "" {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		copies := 1
		if os.Getenv("CSGCLAW_COMPARE_MANAGER_REV") == "baseline" {
			copies = 2
		}
		capture(t, root, scenario{"fresh", "", copies, 0})
		return
	}
	for _, sc := range []scenario{
		{"fresh", "", 1, 0},
		{"restart", "", 1, 1},
		{"restart-again", "", 1, 2},
		{"unverified-copy", rawTemplate, 2, 0},
		{"migrate", string(legacy), 1, 1},
		{"restore", string(legacy), 1, 1},
		{"project", projectRule, 1, 0},
		{"custom-home", projectRule, 0, 0},
		{"legacy-with-project-addition", rawTemplate + "\n" + projectRule, 2, 0},
		{"worker", "", 0, 0},
	} {
		t.Run(sc.name, func(t *testing.T) {
			root := t.TempDir()
			capture(t, root, sc)
		})
	}
}
