package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/app/runtimewiring"
)

func TestAgentToolsRuntimeCatalogAndVersionedUpdates(t *testing.T) {
	for _, tc := range []struct {
		kind, builtin, platform, unsupported string
	}{
		{agents.RuntimeKindCodex, "view_image", "csgclaw_publish_file", "apply_patch"},
		{agents.RuntimeKindDSH, "dsh_files", "dsh_present", "view_image"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			item := completeWorkerAgent("agent-tool-controls", "tool-controls")
			item.RuntimeKind, item.RuntimeName = tc.kind, tc.kind
			item.Status, item.DesiredState = "stopped", "stopped"
			controller := mustNewSeededServiceWithOptions(t, []agents.Agent{item}, runtimewiring.WithDSHRuntime(), runtimewiring.WithCodexRuntime())
			t.Cleanup(func() { _ = controller.Close() })
			saveDriveTestAccount(t)
			if _, err := controller.SetDesiredState(item.ID, agents.DesiredStateStopped, false); err != nil {
				t.Fatal(err)
			}
			h := &Handler{serverNoAuth: true, agentEngine: agentengine.New(controller), agentRuntime: controller}
			request := func(method string, payload any, status int) agentToolsResponse {
				t.Helper()
				var body []byte
				if payload != nil {
					body, _ = json.Marshal(payload)
				}
				r := httptest.NewRequest(method, "http://localhost/api/v1/agents/"+item.ID+"/tools", bytes.NewReader(body))
				r.RemoteAddr = "127.0.0.1:1234"
				r.Header.Set("Origin", "http://localhost")
				r.SetPathValue("id", item.ID)
				w := httptest.NewRecorder()
				h.handleAgentTools(w, r)
				if w.Code != status {
					t.Fatalf("%s status = %d, want %d: %s", method, w.Code, status, w.Body)
				}
				var result agentToolsResponse
				if status == http.StatusOK {
					if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
				}
				return result
			}
			assertTools := func(result agentToolsResponse, enabled bool) {
				t.Helper()
				found := make(map[string]agentToolState)
				for _, tool := range result.Tools {
					found[tool.ID] = tool
				}
				if builtin := found[tc.builtin]; builtin.Group != "builtin" || builtin.Enabled != enabled {
					t.Errorf("builtin = %+v", builtin)
				}
				if platform := found[tc.platform]; platform.Group != "platform" || platform.Enabled != enabled {
					t.Errorf("platform = %+v", platform)
				}
				if _, ok := found[tc.unsupported]; ok {
					t.Errorf("unsupported tool %q exposed", tc.unsupported)
				}
			}
			h.serverNoAuth = false
			initial := request(http.MethodGet, nil, http.StatusOK)
			assertTools(initial, true)
			assertDrive := func(response agentToolsResponse, disabled string) {
				t.Helper()
				if response.DriveID == "" || response.DriveID != currentPersonalDriveID() {
					t.Fatal("missing signed-in personal Drive")
				}
				found := map[string]bool{}
				for _, tool := range response.Tools {
					if isDriveTool(tool.ID) {
						found[tool.ID] = true
						if tool.Group != "platform" || tool.Enabled != (tool.ID != disabled) {
							t.Fatalf("unexpected Drive control: %+v", tool)
						}
					}
				}
				if len(found) != len(driveTools) {
					t.Fatal(found)
				}
			}
			assertDrive(initial, "")
			for _, stale := range []string{"", "previous-account"} {
				request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "drive_id": stale, "states": map[string]bool{driveList: false}}, http.StatusConflict)
			}
			assertDrive(request(http.MethodGet, nil, http.StatusOK), "")
			initial = request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "drive_id": initial.DriveID, "states": map[string]bool{driveList: false}}, http.StatusOK)
			assertDrive(request(http.MethodGet, nil, http.StatusOK), driveList)
			initial = request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "drive_id": initial.DriveID, "states": map[string]bool{driveList: true}}, http.StatusOK)
			assertDrive(initial, "")
			if tc.kind == agents.RuntimeKindCodex && (len(initial.FixedTools) != 1 || initial.FixedTools[0] != "request_user_input") {
				t.Fatal("missing fixed tool")
			}
			initial = request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "states": map[string]bool{"shell_tool": false}}, http.StatusOK)
			grant := map[string]any{"resource_version": initial.ResourceVersion, "states": map[string]bool{"shell_tool": true}}
			request(http.MethodPut, grant, http.StatusForbidden)
			grant["authorize"] = "shell_tool"
			grant["states"] = map[string]bool{"shell_tool": true, tc.builtin: true}
			request(http.MethodPut, grant, http.StatusForbidden)
			grant["states"] = map[string]bool{"shell_tool": true}
			request(http.MethodPut, grant, http.StatusForbidden)
			h.serverNoAuth = true
			initial = request(http.MethodPut, grant, http.StatusOK)
			var granted bool
			for _, tool := range initial.Tools {
				if tool.ID == "shell_tool" {
					granted = tool.Enabled && tool.RequiresAuthorization
				}
			}
			if !granted {
				t.Fatal("explicit grant did not enable Shell")
			}
			assertDrive(request(http.MethodGet, nil, http.StatusOK), "")
			for _, noAuth := range []bool{false, true} {
				h.serverNoAuth = noAuth
				initial = request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "drive_id": initial.DriveID, "states": map[string]bool{driveDelete: false}}, http.StatusOK)
				assertDrive(initial, driveDelete)
				deleteGrant := map[string]any{"resource_version": initial.ResourceVersion, "drive_id": initial.DriveID, "states": map[string]bool{driveDelete: true}}
				request(http.MethodPut, deleteGrant, http.StatusForbidden)
				deleteGrant["authorize"] = driveDelete
				initial = request(http.MethodPut, deleteGrant, http.StatusOK)
				assertDrive(initial, "")
			}
			request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "states": map[string]bool{tc.unsupported: false}}, http.StatusUnprocessableEntity)
			disable := map[string]any{"resource_version": initial.ResourceVersion, "states": map[string]bool{tc.builtin: false, tc.platform: false}}
			changed := request(http.MethodPut, disable, http.StatusOK)
			assertTools(changed, false)
			assertTools(request(http.MethodGet, nil, http.StatusOK), false)
			request(http.MethodPut, disable, http.StatusConflict)
			assertTools(request(http.MethodPut, map[string]any{"resource_version": changed.ResourceVersion, "states": map[string]bool{tc.builtin: true, tc.platform: true}}, http.StatusOK), true)
		})
	}
}

func TestAgentToolsReadOnlyCatalogRejectsUnavailableControls(t *testing.T) {
	t.Setenv("CSGCLAW_EXECUTION_MODE", "read_only")
	item := completeWorkerAgent("agent-read-only-tools", "read-only-tools")
	item.Status, item.DesiredState = "stopped", "stopped"
	controller := mustNewSeededServiceWithOptions(t, []agents.Agent{item}, runtimewiring.WithCodexRuntime())
	t.Cleanup(func() { _ = controller.Close() })
	h := &Handler{agentEngine: agentengine.New(controller), agentRuntime: controller}
	request := func(method string, payload []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/agents/"+item.ID+"/tools", bytes.NewReader(payload))
		r.SetPathValue("id", item.ID)
		w := httptest.NewRecorder()
		h.handleAgentTools(w, r)
		return w
	}
	w := request(http.MethodGet, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET tools status = %d: %s", w.Code, w.Body)
	}
	var result agentToolsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Tools) != 1 || result.Tools[0].ID != "csgclaw_publish_file" {
		t.Fatalf("read-only tools = %+v", result.Tools)
	}
	for _, id := range []string{"shell_tool", "view_image", "csgclaw_upload_file", "csgclaw_generate_image", "csgclaw_generate_video"} {
		body, err := json.Marshal(map[string]any{
			"resource_version": result.ResourceVersion, "states": map[string]bool{id: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if w := request(http.MethodPut, body); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("enable %s status = %d, want 422: %s", id, w.Code, w.Body)
		}
	}
}
