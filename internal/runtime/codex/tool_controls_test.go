package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine/contract"
	agentruntime "csgclaw/internal/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNativeCodexToolControlsAcrossResume(t *testing.T) {
	t.Run("managed configuration", func(t *testing.T) {
		testNativeCodexToolControlsAcrossResume(t, "", ExecutionModeStandard)
	})
	t.Run("trusted project enables Node REPL", func(t *testing.T) {
		testNativeCodexToolControlsAcrossResume(t, "early", ExecutionModeStandard)
	})
	t.Run("trusted project changes during reload", func(t *testing.T) {
		testNativeCodexToolControlsAcrossResume(t, "late", ExecutionModeStandard)
	})
}

func TestNativeCodexReadOnlyDisablesNodeREPL(t *testing.T) {
	testNativeCodexToolControlsAcrossResume(t, "", ExecutionModeReadOnly)
}

func testNativeCodexToolControlsAcrossResume(t *testing.T, trustedProject, mode string) {
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY to the bundled executable")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "host-codex"))
	t.Setenv("CSGCLAW_EXECUTION_MODE", mode)
	readOnly := mode == ExecutionModeReadOnly
	repl := mcp.NewServer(&mcp.Implementation{Name: "fixture-repl", Version: "1"}, nil)
	repl.AddTool(&mcp.Tool{
		Name: "js", Description: "Fixture JavaScript runner",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		t.Error("fixture REPL was invoked")
		return &mcp.CallToolResult{}, nil
	})
	mcpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return repl }, nil))
	defer mcpServer.Close()
	catalogs := make(chan map[string]bool, 10)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []struct {
				Name  string
				Tools []struct{ Name string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		names := make(map[string]bool)
		for _, tool := range payload.Tools {
			names[tool.Name] = true
			if strings.HasPrefix(tool.Name, "mcp__") {
				for _, nested := range tool.Tools {
					names[tool.Name+"__"+nested.Name] = true
				}
			}
		}
		catalogs <- names
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"fixture\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"id\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture\",\"status\":\"completed\"}}\n\n")
	}))
	defer model.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	const runtimeID = "rt-agent"
	profile := agentruntime.Profile{Provider: "openai", ModelID: "gpt-5.2", BaseURL: model.URL + "/v1", APIKey: "fixture"}
	var thread string
	states := []bool{true, false, true}
	if readOnly {
		// Leave the shell control at its default so the test checks the
		// read-only policy itself, including after a cold resume.
		states = []bool{true, true}
	}
	for i, enabled := range states {
		nodeREPL := map[string]any{"node_repl": map[string]any{"url": mcpServer.URL, "required": true}}
		var servers map[string]any
		if enabled {
			servers = nodeREPL
		}
		if readOnly {
			servers["fixture_other"] = map[string]any{"url": mcpServer.URL, "required": true}
		}
		options := map[string]any{"memory_mode": "disabled"}
		if !enabled {
			options[agentruntime.ToolStatesOption] = map[string]any{"shell_tool": false, "view_image": false}
		}
		rt := New(Dependencies{
			SharedHome: filepath.Join(root, "codex-shared"), DisableNativeMemory: true,

			BinaryProvider: fakeBinaryProvider{path: binary},
			EventSink:      NewEventSink(),
			AgentHome:      func(string) (string, error) { return filepath.Join(root, "agent"), nil },
			ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
				return AgentRef{ID: "agent", Name: "agent", Profile: profile, RuntimeOptions: options, MCPServers: servers}, nil
			},
		})
		t.Cleanup(func() { _ = rt.Close() })
		layout := rt.Layout(filepath.Join(root, "agent"))
		project := filepath.Join(layout.WorkspaceRoot, ".codex")
		writeProjectConfig := func() {
			t.Helper()
			projectConfig := fmt.Sprintf("[features]\nview_image = false\nshell_tool = false\nunified_exec = false\n[mcp_servers.node_repl]\nurl = %q\nenabled = true\n", mcpServer.URL)
			if err := os.WriteFile(filepath.Join(project, configFileName), []byte(projectConfig), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if thread == "" {
			if trustedProject != "" {
				for _, dir := range []string{project, filepath.Dir(layout.SkillsRoot)} {
					if err := os.MkdirAll(dir, 0700); err != nil {
						t.Fatal(err)
					}
				}
				if trustedProject == "early" {
					writeProjectConfig()
				}
				trust := fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n", layout.WorkspaceRoot)
				if err := os.WriteFile(filepath.Join(filepath.Dir(layout.SkillsRoot), configFileName), []byte(trust), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := rt.New(ctx, agentruntime.Spec{RuntimeID: runtimeID, AgentID: "agent", AgentName: "agent", Profile: profile}); err != nil {
				t.Fatal(err)
			}
		}
		run := func(contractID string, conversation contract.ConversationKey) {
			t.Helper()
			result := rt.Conversation(runtimeID).Run(ctx, contract.TurnRequest{
				ID: contract.TurnID(contractID), ConversationKey: conversation,
				Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "Hello"}},
			}, nil)
			if result.Status != contract.TurnSucceeded {
				t.Fatalf("turn = %+v, error = %+v", result, result.Error)
			}
			select {
			case names := <-catalogs:
				if readOnly {
					if names["exec_command"] || names["write_stdin"] || names["mcp__node_repl__js"] {
						t.Errorf("read-only catalog contains execution tools: %v", names)
					}
					if !names["mcp__fixture_other__js"] {
						t.Errorf("unrelated HTTP MCP tool was removed: %v", names)
					}
					return
				}
				for _, tool := range []string{"exec_command", "write_stdin", "view_image", "mcp__node_repl__js"} {
					if names[tool] != enabled {
						t.Errorf("tool %s advertised = %t, want %t (catalog %v)", tool, names[tool], enabled, names)
					}
				}
			default:
				t.Fatal("no model tool catalog captured")
			}
		}
		run(fmt.Sprintf("tool-controls-%d", i), "tool-controls")
		if !enabled {
			if trustedProject == "late" {
				writeProjectConfig()
				err := rt.RefreshAgentMCP(ctx, "agent", 1)
				if err == nil || !strings.Contains(err.Error(), "restart the agent to reload MCP tools") {
					t.Fatalf("expected project reload to require a restart, got %v", err)
				}
				if err := os.Remove(filepath.Join(project, configFileName)); err != nil {
					t.Fatal(err)
				}
			}
			// This process started without node_repl. Adding a real HTTP
			// server while shell is off must reload it as disabled.
			servers = nodeREPL
			if err := rt.RefreshAgentMCP(ctx, "agent", 1); err != nil {
				t.Fatal(err)
			}
			run("tool-controls-existing-after-reload", "tool-controls")
			run("tool-controls-after-reload", "tool-controls-reload")
			servers = map[string]any{}
			if err := rt.RefreshAgentMCP(ctx, "agent", 2); err != nil {
				t.Fatal(err)
			}
			run("tool-controls-existing-after-removal", "tool-controls")
			run("tool-controls-after-removal", "tool-controls-removal")
		}
		meta, err := rt.readSessionMetadata(runtimeID)
		if err != nil {
			t.Fatal(err)
		}
		current := meta.ConversationSessions["tool-controls"]
		if current == "" || thread != "" && current != thread {
			t.Fatalf("native thread changed: previous = %q, current = %q", thread, current)
		}
		thread = current
		if err := rt.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDisabledPlatformToolRejectsExistingThreadCall(t *testing.T) {
	manager := &appServerManager{}
	for _, tool := range (&Runtime{}).ToolControls(agentruntime.Handle{}) {
		if tool.Group != agentruntime.PlatformTools {
			continue
		}
		t.Run(tool.ID, func(t *testing.T) {
			live := &liveSession{
				spec:                  SessionSpec{ToolOptions: map[string]any{agentruntime.ToolStatesOption: map[string]any{tool.ID: false}}},
				filePublishingThreads: map[string]bool{"thread": true},
			}
			params, err := json.Marshal(map[string]any{
				"threadId": "thread", "turnId": "turn", "callId": "call", "tool": tool.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			response, err := manager.handleAppServerDynamicToolCall("runtime", live, appServerServerRequest{Params: params})
			if err != nil {
				t.Fatal(err)
			}
			if result, ok := response.(map[string]any); !ok || result["success"] != false {
				t.Fatalf("disabled tool response = %#v", response)
			}
		})
	}
}

func TestCodexReadOnlyToolControlsOnlyExposeFilePublication(t *testing.T) {
	t.Setenv("CSGCLAW_EXECUTION_MODE", ExecutionModeReadOnly)
	controls := (&Runtime{}).ToolControls(agentruntime.Handle{})
	if len(controls) != 1 || controls[0].ID != appServerPublishFileToolName {
		t.Fatalf("read-only controls = %+v, want file publication only", controls)
	}
}
