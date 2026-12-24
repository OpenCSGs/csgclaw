package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/driveworkspace"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/workspace"
	"csgclaw/internal/taskconfig"
)

func TestAgentDriveToolsFollowCurrentAccount(t *testing.T) {
	signInDriveTestAccount(t)
	previousID := currentPersonalDriveID()
	worker := agent.Agent{ID: "agent-dev", RuntimeKind: agent.RuntimeKindCodex}
	// Older versions stored the signed-in Drive ID for enabled tools.
	worker.RuntimeOptions = map[string]any{agentruntime.ToolStatesOption: map[string]any{driveList: previousID, driveDelete: false}}
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(); err != nil {
		t.Fatal(err)
	}
	if len(enabledDriveTools(worker, false)) != 0 {
		t.Fatal("Drive tools available while signed out")
	}
	account := auth.Account{UserID: "bob", UserUUID: "uuid-bob", BaseURL: auth.StageCSGHubBaseURL}
	if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-token"}, Account: account}); err != nil {
		t.Fatal(err)
	}
	currentID := currentPersonalDriveID()
	if currentID == "" || currentID == previousID {
		t.Fatal("expected a different signed-in Drive")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := newAppTaskTestHandler(t)
	h.svc.(appTaskTestRecords).records[worker.ID] = worker
	h.workspace = openDriveWorkspace{root: root, mounted: true, resource: currentID}
	if _, err := h.agentDriveFiles(t.Context(), worker.ID, driveList); err != nil {
		t.Fatal(err)
	}
	if _, err := h.agentDriveFiles(t.Context(), worker.ID, driveDelete); !errors.Is(err, driveworkspace.ErrDriveDenied) {
		t.Fatalf("disabled delete after account switch: %v", err)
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
	// An already-connected MCP client must respect tool changes.
	controls := []agentruntime.ToolControl{{ID: driveDelete}}
	worker.RuntimeOptions, _ = updateAgentToolOptions(worker.RuntimeOptions, controls, map[string]*bool{driveDelete: new(false)})
	records[worker.ID] = worker
	denyTaskTool(t, client, driveDelete, map[string]any{"path": "projects", "is_dir": true})
	worker.RuntimeOptions, _ = updateAgentToolOptions(worker.RuntimeOptions, controls, map[string]*bool{driveDelete: new(true)})
	if _, saved := worker.RuntimeOptions[agentruntime.ToolStatesOption]; saved {
		t.Fatal("re-enabling the only disabled tool should restore the default settings")
	}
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

func TestDriveTaskAndAgentRefreshExpiredOAuth(t *testing.T) {
	for _, caller := range []string{"task", "agent"} {
		t.Run(caller, func(t *testing.T) {
			signInDriveTestAccount(t)
			svc := auth.Default()
			previous := svc.HTTPClient
			t.Cleanup(func() { svc.HTTPClient = previous })
			driveID := currentPersonalDriveID()
			record, _, err := svc.Store.Load()
			if err != nil {
				t.Fatal(err)
			}
			site := record.Account.BaseURL
			record.Account.LoginMethod = auth.LoginMethodOAuth
			record.OAuth = &auth.OAuthSession{
				ID: "grant", Issuer: site, ClientID: "drive",
				TokenEndpoint: site + "/token", RevocationEndpoint: site + "/revoke",
				RefreshToken: "test-refresh", ExpiresAt: time.Now().Add(-time.Minute),
			}
			if err := svc.Store.Save(record); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			svc.HTTPClient = &http.Client{Transport: oauthAPITransport(func(r *http.Request) string {
				if r.URL.Path != "/token" {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				calls.Add(1)
				return `{"token_type":"Bearer","access_token":"new-access","refresh_token":"new-refresh","expires_in":1800}`
			})}
			worker := agent.Agent{ID: "agent-dev", RuntimeKind: agent.RuntimeKindCodex}
			if got := enabledDriveTools(worker, false); len(got) != len(driveTools) || calls.Load() != 0 {
				t.Fatalf("tool discovery returned %d tools with %d refreshes", len(got), calls.Load())
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			h := newAppTaskTestHandler(t)
			h.svc.(appTaskTestRecords).records[worker.ID] = worker
			h.workspace = openDriveWorkspace{root: root, mounted: true, resource: driveID}
			for range 2 {
				if caller == "task" {
					dir, err := agent.ResolveTaskDriveContext(t.Context(), taskconfig.Config{DriveID: driveID}, true)
					if err != nil || dir.DriveID() != driveID {
						t.Fatalf("resolve task directory: %v", err)
					}
				} else if _, err := h.agentDriveFiles(t.Context(), worker.ID, driveList); err != nil {
					t.Fatal(err)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("got %d token rotations", calls.Load())
			}
		})
	}
}
