package dsh

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/dshcli"
	agentruntime "csgclaw/internal/runtime"
)

func TestNativeDSHToolControlsAcrossRestart(t *testing.T) {
	binary := os.Getenv("CSGCLAW_TEST_DSH_BINARY")
	if binary == "" {
		t.Skip("set CSGCLAW_TEST_DSH_BINARY")
	}
	catalogs := make(chan map[string]bool, 10)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []struct{ Function struct{ Name string } }
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		names := make(map[string]bool)
		for _, tool := range payload.Tools {
			names[tool.Function.Name] = true
		}
		catalogs <- names
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"OK\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	profile := agentruntime.Profile{BaseURL: model.URL + "/v1", APIKey: "fixture", ModelID: "fixture"}
	home := filepath.Join(t.TempDir(), "agent")
	const runtimeID = "rt-agent"
	var options map[string]any
	rt := New(Dependencies{
		ResolveBinary: func(context.Context) (dshcli.Info, error) { return dshcli.Info{Path: binary}, nil },
		AgentHome:     func(string) (string, error) { return home, nil },
		ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "agent", RuntimeID: runtimeID, Profile: profile, RuntimeOptions: options}, nil
		},
	})
	defer rt.Close()
	if err := rt.Provision(ctx, agentruntime.ProvisionRequest{AgentID: "agent", RuntimeID: runtimeID, Profile: profile}); err != nil {
		t.Fatal(err)
	}
	handle, err := rt.New(ctx, agentruntime.Spec{AgentID: "agent", RuntimeID: runtimeID, Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	shell := "bash"
	if dshShellPlugin() == "tool-pwsh" {
		shell = "pwsh"
	}
	hasPresentControl := func() bool {
		return slices.ContainsFunc(rt.ToolControls(handle), func(control agentruntime.ToolControl) bool {
			return control.ID == presentToolControl
		})
	}

	for i, enabled := range []bool{true, false, true} {
		if i > 0 {
			if _, err := rt.Stop(ctx, handle); err != nil {
				t.Fatal(err)
			}
			options = nil
			if !enabled {
				options = map[string]any{agentruntime.ToolStatesOption: map[string]any{
					"shell_tool": false, "dsh_files": false, "dsh_file_search": false, "dsh_todo": false, "dsh_present": false,
				}}
			}
			if _, err := rt.Start(ctx, handle); err != nil {
				t.Fatal(err)
			}
		}
		if !hasPresentControl() {
			t.Fatal("the present control must remain available when deliberately disabled")
		}
		result := rt.Conversation(runtimeID).Run(ctx, contract.TurnRequest{
			ID: contract.TurnID(fmt.Sprintf("tool-controls-%d", i)), ConversationKey: "tool-controls",
			Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "Hello"}},
		}, nil)
		if result.Status != contract.TurnSucceeded {
			t.Fatalf("turn = %+v, error = %+v", result, result.Error)
		}
		select {
		case names := <-catalogs:
			for _, tool := range []string{shell, "read", "write", "edit", "grep", "glob", "todo_write", "present"} {
				if names[tool] != enabled {
					t.Errorf("tool %s advertised = %t, want %t (catalog %v)", tool, names[tool], enabled, names)
				}
			}
		default:
			t.Fatal("no model tool catalog captured")
		}
	}
	if runtime.GOOS != "windows" {
		if _, err := rt.Stop(ctx, handle); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CSGCLAW_TEST_DSH_REAL_BINARY", binary)
		binary = filepath.Join(t.TempDir(), "reject-present-overlay")
		script := `#!/bin/sh
for arg do
  case "$arg" in */csgclaw.patch.yml) exit 1;; esac
done
exec "$CSGCLAW_TEST_DSH_REAL_BINARY" "$@"
`
		if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := rt.Start(ctx, handle); err != nil {
			t.Fatal(err)
		}
		if hasPresentControl() {
			t.Fatal("the present control was advertised after its overlay failed")
		}
	}

}
