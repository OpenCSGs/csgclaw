package api

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/driveworkspace"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/workspace"
)

func TestAgentPersonalDriveToolsRequireValidAccountAndSettings(t *testing.T) {
	if toolControlEnabled(nil, driveDelete, "") {
		t.Fatal("Drive deletion enabled without a signed-in account")
	}
	for _, states := range []any{"invalid", map[string]any{driveDelete: "other-account"}, map[string]any{driveDelete: false}} {
		if toolControlEnabled(map[string]any{agentruntime.ToolStatesOption: states}, driveDelete, "current-account") {
			t.Fatalf("unexpected Drive deletion access for %v", states)
		}
	}
}

func TestAgentPersonalDriveTools(t *testing.T) {
	signInDriveTestAccount(t)
	driveID := currentPersonalDriveID()
	if driveID == "" {
		t.Fatal("missing personal Drive")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := newAppTaskTestHandler(t)
	h.workspace = openDriveWorkspace{root: root, mounted: true, resource: driveID}
	h.appPlatformAgents = make(map[string]string)
	records := h.svc.(appTaskTestRecords).records
	worker := records["agent-dev"]
	worker.RuntimeKind = agent.RuntimeKindCodex
	records[worker.ID] = worker
	h.registerAppPlatformTools(worker.ID)
	catalog := h.apps.PlatformTools(worker.ID)
	for _, prompt := range []string{"Upload to Drive", "上传到云盘"} {
		input, err := json.Marshal([]map[string]string{{"role": "user", "content": prompt}})
		if err != nil {
			t.Fatal(err)
		}
		names := turnPlatformTools(input, catalog)
		for _, tool := range driveTools {
			if !slices.Contains(names, tool.name) {
				t.Errorf("missing %q for %q", tool.name, prompt)
			}
		}
	}
	client := taskMCPClient(t, h, worker.ID)
	listed, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range driveTools {
		found := false
		for _, entry := range listed.Tools {
			if entry.Name == tool.name && entry.Annotations.ReadOnlyHint == tool.readOnly {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing tool or incorrect annotations: %s", tool.name)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Report.txt"), []byte("artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	turn := workspace.Turn{Context: t.Context(), Directory: dir}
	files, err := h.agentDriveFiles(t.Context(), worker.ID, driveUpload)
	if err != nil {
		t.Fatal(err)
	}
	target, err := uploadDriveFile(t.Context(), turn, files, "Report.txt", "projects/June")
	if err != nil || target.Path != "projects/June/Report.txt" {
		t.Fatalf("upload = %+v, %v", target, err)
	}
	if data, err := root.ReadFile(target.Path); err != nil || string(data) != "artifact" {
		t.Fatalf("uploaded contents: %q, %v", data, err)
	}
	if _, err = uploadDriveFile(t.Context(), turn, files, "Report.txt", "projects/June"); !errors.Is(err, driveworkspace.ErrFileExists) {
		t.Fatalf("duplicate = %v", err)
	}
	if _, err = uploadDriveFile(t.Context(), turn, files, "Report.txt", "../escape"); !errors.Is(err, driveworkspace.ErrFilePath) {
		t.Fatalf("invalid directory = %v", err)
	}
	denyTaskTool(t, client, driveUpload, map[string]any{"source_path": "Report.txt", "directory": "unbound"})
	var entries []driveListEntry
	callTaskTool(t, client, driveList, map[string]any{"directory": "projects/June"}, &entries)
	if len(entries) != 1 || entries[0].Path != target.Path {
		t.Fatal(entries)
	}
	var matches driveworkspace.SearchResults
	callTaskTool(t, client, driveSearch, map[string]any{"query": "REPORT"}, &matches)
	if matches.Status != "ready" || !slices.Equal(matches.Entries, []driveworkspace.EntryRef{target}) {
		t.Fatal(matches)
	}
	denyTaskTool(t, client, driveDelete, map[string]any{"path": "", "is_dir": true})
	denyTaskTool(t, client, driveDelete, map[string]any{"path": "projects", "is_dir": false})
	// An already-connected MCP client cannot use a revoked or foreign grant.
	controls := []agentruntime.ToolControl{{ID: driveDelete}}
	worker.RuntimeOptions, _ = updateAgentToolOptions(worker.RuntimeOptions, controls, map[string]*bool{driveDelete: new(false)}, driveID)
	records[worker.ID] = worker
	denyTaskTool(t, client, driveDelete, map[string]any{"path": "projects", "is_dir": true})
	worker.RuntimeOptions, _ = updateAgentToolOptions(worker.RuntimeOptions, controls, map[string]*bool{driveDelete: new(true)}, "another-account")
	records[worker.ID] = worker
	denyTaskTool(t, client, driveDelete, map[string]any{"path": "projects", "is_dir": true})
	worker.RuntimeOptions, _ = updateAgentToolOptions(worker.RuntimeOptions, controls, map[string]*bool{driveDelete: new(true)}, driveID)
	records[worker.ID] = worker
	callTaskTool(t, client, driveDelete, map[string]any{"path": "projects", "is_dir": true}, nil)
	if _, err := root.Stat(target.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	t.Setenv("CSGCLAW_EXECUTION_MODE", "read_only")
	h.registerAppPlatformTools(worker.ID)
	tools := h.apps.PlatformTools(worker.ID)
	if tools[driveList] == nil || tools[driveSearch] == nil || tools[driveDelete] != nil || tools[driveUpload] != nil {
		t.Fatal("wrong read-only Drive catalog")
	}
}
