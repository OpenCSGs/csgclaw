package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	agentruntime "csgclaw/internal/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPlatformDiscoveryPermissions(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.appPlatformAgents = map[string]string{}
	const id = "agent-manager"
	records := h.svc.(appTaskTestRecords).records
	for _, key := range []string{id, "agent-dev"} {
		a := records[key]
		a.RuntimeKind = agent.RuntimeKindCodex
		records[key] = a
	}

	t.Setenv("CSGCLAW_EXECUTION_MODE", "standard")
	h.registerAppPlatformTools(id)
	manager := taskMCPClient(t, h, id)
	list := func() []*mcp.Tool {
		result, err := manager.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.Tools
	}
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	source, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Ask dev to participate"})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"room_id": room.ID, "source_message_id": source.ID, "title": "Participation"}
	const unavailable = `unknown tool "room_task_create"`
	denied := func(client *mcp.ClientSession, want string) {
		t.Helper()
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "room_task_create", Arguments: args})
		if want == unavailable {
			// The worker's MCP catalog excludes the operation entirely.
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected unavailable tool, got %v", err)
			}
		} else {
			if err != nil || !result.IsError || len(result.Content) != 1 {
				t.Fatalf("expected permission denial, got %+v %v", result, err)
			}
			msg, ok := result.Content[0].(*mcp.TextContent)
			if !ok || msg.Text != want {
				t.Fatalf("expected %q, got %+v", want, msg)
			}
		}
		if len(h.roomTaskSvc.List(room.ID)) != 0 {
			t.Fatal("restricted task created")
		}
	}
	h.registerAppPlatformTools("agent-dev")
	worker := taskMCPClient(t, h, "agent-dev")
	denied(worker, "only this room's Manager may coordinate tasks")
	before := list()
	h.platformDiscovery = true
	h.registerAppPlatformTools(id)
	h.registerAppPlatformTools("agent-dev")

	var names []string
	query := func(q string) map[string]any { return map[string]any{"query": q} }
	callTaskTool(t, manager, discoverPlatform, query("browser"), &names)
	if !slices.Contains(names, "browser_list") {
		t.Fatal(names)
	}
	callTaskTool(t, manager, discoverPlatform, query("built-in browser sessions"), &names)
	if !slices.Contains(names, "browser_list") {
		t.Fatal(names)
	}
	callTaskTool(t, manager, discoverPlatform, query("room_task_create"), &names)
	if !slices.Equal(names, []string{"room_task_create"}) {
		t.Fatal(names)
	}
	var help mcp.Tool
	callTaskTool(t, manager, discoverPlatform, map[string]any{"query": "room_task_create", "help": true}, &help)
	if help.Name != "room_task_create" || help.InputSchema == nil {
		t.Fatal("missing tool help", help)
	}
	denyTaskTool(t, worker, discoverPlatform, map[string]any{"query": "room_task_create", "help": true})
	denyTaskTool(t, manager, discoverPlatform, query("unknown operation"))
	denyTaskTool(t, manager, discoverPlatform, map[string]any{"query": 42})
	denyTaskTool(t, manager, "browser_list", map[string]any{"room_id": 42})
	denyTaskTool(t, worker, discoverPlatform, query("room_task_create"))
	denied(worker, unavailable)
	old := h.apps.Revision(id)
	a := records[id]
	a.Role = agent.RoleWorker
	records[id] = a
	// Invoke the previously discovered handler before any catalog refresh.
	denied(manager, "only the Manager can perform this operation")
	denyTaskTool(t, manager, discoverPlatform, query("room_task_create"))
	denied(manager, unavailable)
	if h.apps.Revision(id) <= old {
		t.Fatal("role change did not invalidate catalog")
	}
	a.Role = agent.RoleManager
	records[id] = a
	h.registerAppPlatformTools(id)
	callTaskTool(t, manager, discoverPlatform, query("room_task_create"), &names)
	t.Setenv("CSGCLAW_EXECUTION_MODE", "read_only")
	denied(manager, "read-only Agent cannot perform this operation")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			result, err := manager.CallTool(context.Background(), &mcp.CallToolParams{Name: discoverPlatform, Arguments: query("room_task_create")})
			if err == nil && !result.IsError {
				t.Error("revoked tool discovered")
			}
		})
	}
	wg.Wait()
	denied(manager, "read-only Agent cannot perform this operation")
	t.Setenv("CSGCLAW_EXECUTION_MODE", "standard")
	h.platformDiscovery = false
	h.registerAppPlatformTools(id)
	if !reflect.DeepEqual(before, list()) {
		t.Fatal("rollback changed original definitions")
	}
}

func TestPlatformArgumentFeedback(t *testing.T) {
	h, room, _ := repositoryTestRoom(t)
	h.appPlatformAgents = make(map[string]string)
	const actor = "agent-manager"
	h.registerAppPlatformTools(actor)
	tool := h.apps.PlatformTools(actor)["room_scion_work"]
	schema := tool.InputSchema.(map[string]any)
	called := false
	h.platformBatch = []apps.PlatformRegistration{}
	h.addScopedPlatformTool(func(_ string, name string, _ *mcp.CallToolRequest, args map[string]any) error {
		return h.scopeAppPlatformRoomConversation(actor, name, roomToolConversation(t, room.ID, ""), "source", args)
	}, actor, tool.Name, tool.Description, schema["properties"].(map[string]any), schema["required"].([]string), false,
		func(context.Context, *mcp.CallToolRequest, map[string]any) (any, error) {
			called = true
			return nil, nil
		})
	handler := h.platformBatch[0].Handler
	for _, tc := range []struct {
		input string
		want  string
	}{
		{`{"title":"播客页面开发","kind":"feature","parent":38}`, `operation="create"`},
		{`{"operation":"private-value"}`, "one of"},
		{`{"operation":"assign","number":"private-value"}`, "number. Expected integer >= 1"},
		{`{"operation":"create","blocked_by":[0]}`, "blocked_by. Expected array of integer >= 1"},
		{`{"operation":"create","kind":"private-value"}`, "kind. Expected one of"},
		{`{"operation":"create","private-value":"x"}`, "unexpected field"},
	} {
		result, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(tc.input)}})
		if err != nil || !result.IsError || called {
			t.Fatal("invalid arguments reached the handler", err)
		}
		msg := result.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(msg, tc.want) || strings.Contains(msg, "private-value") {
			t.Fatalf("expected %q without argument values, got %q", tc.want, msg)
		}
	}
	result, err := handler(t.Context(), &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{"operation":"create","title":"播客页面开发","parent":38}`)}})
	if err != nil || result.IsError || !called {
		t.Fatal("corrected call failed", err)
	}
}

func TestPlatformDiscoveryTurnIsolation(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.platformDiscovery = true
	h.appPlatformAgents = map[string]string{}
	const id = "agent-manager"
	records := h.svc.(appTaskTestRecords).records
	a := records[id]
	a.RuntimeKind = agent.RuntimeKindCodex
	records[id] = a
	const call = `{"type":"function_call","name":"discover_platform_tools","namespace":"mcp__csgclaw","arguments":"{\"query\":\"room_task_create\"}"}`
	project := func(items string) bool {
		raw := []byte(`{"input":[` + items + `],"tools":[{"type":"namespace","name":"mcp__csgclaw","tools":[{"name":"discover_platform_tools"},{"name":"room_task_create"},{"name":"self_get"}]}]}`)
		var out struct{ Tools json.RawMessage }
		if err := json.Unmarshal(h.projectPlatformTools(id, raw), &out); err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(out.Tools), "room_task_create")
	}
	if !project(call) || project(call+`,{"role":"user","content":[]}`) {
		t.Fatal("turn boundary")
	}
	a.Role = agent.RoleWorker
	records[id] = a
	if project(call) {
		t.Fatal("stale discovery after role change")
	}
}

func TestPlatformDiscoveryReentrantRevision(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.platformDiscovery = true
	h.appPlatformAgents = map[string]string{}
	const id = "agent-manager"
	records := h.svc.(appTaskTestRecords).records
	a := records[id]
	a.RuntimeKind = agent.RuntimeKindCodex
	records[id] = a
	var notifications int
	service, err := apps.NewService(filepath.Join(t.TempDir(), "state.json"), apps.Options{
		ReadOnly: h.connectorReadOnlyAgent,
		OnCatalogChanged: func(key string, rev uint64) {
			notifications++
			if key != id || h.platformCatalogRevision(key) != rev {
				t.Error("unexpected catalog revision")
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	h.apps = service
	t.Setenv("CSGCLAW_EXECUTION_MODE", "standard")
	before := h.platformCatalogRevision(id)
	a.Role = agent.RoleWorker
	records[id] = a
	done := make(chan uint64, 1)
	go func() { done <- h.platformCatalogRevision(id) }()
	select {
	case rev := <-done:
		if rev != before+1 || notifications != 1 {
			t.Fatal("role change did not publish once")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("catalog notification deadlocked")
	}
	t.Setenv("CSGCLAW_EXECUTION_MODE", "read_only")
	if h.platformCatalogRevision(id) != before+2 || notifications != 2 {
		t.Fatal("permission change did not publish once")
	}
}

func TestPlatformDiscoveryProjectionOrder(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.platformDiscovery = true
	h.appPlatformAgents = map[string]string{}
	const id = "agent-manager"
	records := h.svc.(appTaskTestRecords).records
	a := records[id]
	a.RuntimeKind = agent.RuntimeKindCodex
	records[id] = a
	if got := selectPlatformTools(h.platformCatalog(id), "a"); len(got) != 8 {
		t.Fatal(got)
	}
	const input = `{"z":0,"input":[{"role":"user","content":"浏览器"},{"type":"function_call","namespace":"mcp__csgclaw","name":"discover_platform_tools","arguments":"{\"query\":\"agents_list\"}"}],"tools":[{"type":"namespace","name":"mcp__csgclaw","tools":`
	const tail = `}],"a":"<keep>"}`
	raw := input + `[{"name":"app_unknown"},{"name":"agents_list"},{"name":"browser_list"},{"name":"discover_platform_tools"},{"name":"self_get"}]` + tail
	want := input + `[{"name":"discover_platform_tools"},{"name":"self_get"},{"name":"browser_list"},{"name":"agents_list"}]` + tail
	if got := string(h.projectPlatformTools(id, []byte(raw))); got != want {
		t.Fatal(got)
	}
}

func TestPlatformDiscoveryStartup(t *testing.T) {
	h := newAppTaskTestHandler(t)
	const id = "agent-manager"
	records := h.svc.(appTaskTestRecords).records
	a := records[id]
	a.RuntimeKind = agent.RuntimeKindCodex
	records[id] = a
	for _, flag := range []string{"1", ""} {
		t.Setenv("CSGCLAW_TOOL_DISCOVERY", flag)
		if err := h.EnableConnectors(filepath.Join(t.TempDir(), "apps.json")); err != nil {
			t.Fatal(err)
		}
		// A runtime environment change must not affect registration or projection.
		t.Setenv("CSGCLAW_TOOL_DISCOVERY", map[bool]string{true: "1"}[flag == ""])
		h.registerAppPlatformTools(id)
		enabled := flag == "1"
		if (h.apps.PlatformTools(id)[discoverPlatform] != nil) != enabled {
			t.Fatal("registration changed after startup")
		}
		body := []byte(`{"tools":[{"name":"mcp__csgclaw","type":"namespace","tools":[{"name":"discover_platform_tools"},{"name":"browser_list"}]}]}`)
		if strings.Contains(string(h.projectPlatformTools(id, body)), "browser_list") == enabled {
			t.Fatal("projection changed after startup")
		}
		if err := h.CloseConnectors(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScionPreloadRespectsCatalog(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":"请在本次 Scion 仓库协作"}]`)
	tools := map[string]*mcp.Tool{"room_scion_inspect": {}, "room_task_create": {}}
	if got := turnPlatformTools(input, tools); !slices.Equal(got, []string{"room_scion_inspect"}) {
		t.Fatal(got)
	}
	tools["room_scion_work"] = &mcp.Tool{}
	tools["room_scion_tools"] = &mcp.Tool{}
	tools["room_scion_call"] = &mcp.Tool{}
	tools["room_scion_people"] = &mcp.Tool{}
	want := []string{"room_scion_call", "room_scion_inspect", "room_scion_people", "room_scion_tools", "room_scion_work"}
	if got := turnPlatformTools(input, tools); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	if got := selectPlatformTools(tools, "scion"); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}

func TestDisabledBrowserAndNativeToolsAreHidden(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.platformDiscovery = true
	h.appPlatformAgents = map[string]string{}
	const id = "agent-dev"
	records := h.svc.(appTaskTestRecords).records
	a := records[id]
	a.RuntimeKind = agent.RuntimeKindCodex
	records[id] = a
	h.registerAppPlatformTools(id)
	client := taskMCPClient(t, h, id)
	var names []string
	query := map[string]any{"query": "browser"}
	callTaskTool(t, client, discoverPlatform, query, &names)
	if !slices.Contains(names, "browser_list") {
		t.Fatal(names)
	}

	a.RuntimeOptions = map[string]any{agentruntime.ToolStatesOption: map[string]any{
		browserToolControl: false, "csgclaw_generate_image": false, "csgclaw_upload_file": false,
	}}
	records[id] = a
	h.registerAppPlatformTools(id)
	denyTaskTool(t, client, discoverPlatform, query)
	listed, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if platformGroup(tool.Name) == "browser" || tool.Name == "csgclaw_upload_file" {
			t.Fatalf("disabled tool listed: %s", tool.Name)
		}
	}
	body := []byte(`{"tools":[{"type":"tool_search"},{"type":"function","name":"csgclaw_generate_image"},{"type":"function","name":"csgclaw_publish_file"},{"type":"namespace","name":"mcp__csgclaw","tools":[{"name":"browser_list"},{"name":"csgclaw_upload_file"},{"name":"self_get"}]}]}`)
	filtered := string(h.filterDisabledResponseTools(id, body))
	for _, disabled := range []string{"browser_list", "csgclaw_generate_image", "csgclaw_upload_file"} {
		if strings.Contains(filtered, disabled) {
			t.Fatalf("disabled tool in model request: %s", filtered)
		}
	}
	for _, enabled := range []string{"tool_search", "csgclaw_publish_file", "self_get"} {
		if !strings.Contains(filtered, enabled) {
			t.Fatalf("enabled tool missing: %s", filtered)
		}
	}

	a.RuntimeOptions = nil
	records[id] = a
	h.registerAppPlatformTools(id)
	callTaskTool(t, client, discoverPlatform, query, &names)
	if !slices.Contains(names, "browser_list") || string(h.filterDisabledResponseTools(id, body)) != string(body) {
		t.Fatal("re-enabled tools must be discoverable again")
	}
}

func TestPlatformDiscoveryLocalizedHintsAndQualifiedNames(t *testing.T) {
	catalog := map[string]*mcp.Tool{"messages_read": {}, "room_get": {}, "agents_list": {}, "browser_list": {}, "room_task_create": {}}
	for _, tc := range []struct {
		user string
		want []string
	}{
		{"查看群聊里的未读消息", []string{"messages_read", "room_get"}},
		{"列出所有智能体", []string{"agents_list"}},
		{"打开网页截图", []string{"browser_list"}},
		{"call mcp__csgclaw__room_get", []string{"room_get"}},
		{"mcp__csgclaw__agent_delete", nil},
	} {
		raw, _ := json.Marshal([]map[string]string{{"role": "user", "content": "browser task"}, {"role": "user", "content": tc.user}})
		if got := turnPlatformTools(raw, catalog); !slices.Equal(got, tc.want) {
			t.Fatalf("%s: %v", tc.user, got)
		}
	}
}
