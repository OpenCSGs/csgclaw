package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	agentruntime "csgclaw/internal/runtime"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const discoverPlatform = "discover_platform_tools"

func managerOperation(name string) bool {
	switch name {
	case "room_create", "room_members_add", "agent_task_create", "agent_create_from_template", "agent_start", "agent_stop", "agent_recreate", "agent_delete", "agent_update",
		"room_task_create", "room_task_plan", "room_task_start", "room_task_dispatch", "room_task_review", "room_task_report", "room_task_stop", "room_task_recover", "room_tasks_retry_delivery":
		return true
	}
	return false
}

func platformToolControlID(name string) string {
	if platformGroup(name) == "browser" {
		return browserToolControl
	}
	return name
}

func platformGroup(name string) string {
	switch {
	case isDriveTool(name):
		return "drive"
	case name == "computer_use":
		return "desktop"
	case strings.HasPrefix(name, "browser_"):
		return "browser"
	case name == discoverPlatform || name == "self_get" || strings.HasPrefix(name, "skill_") || strings.HasPrefix(name, "csgclaw_") || name == "apps_list" || name == "app_setup":
		return "base"
	default:
		return "collaboration"
	}
}

func (h *Handler) platformCatalog(id string) map[string]*mcp.Tool {
	h.registerAppPlatformTools(id)
	tools := h.apps.PlatformTools(id)
	agent, _ := h.svc.Agent(id)
	manager := h.agentPlatformManager(id)
	readOnly := h.connectorReadOnlyAgent(id)
	for name, t := range tools {
		if !agentruntime.ToolEnabled(agent.RuntimeOptions, platformToolControlID(name)) ||
			(!manager && managerOperation(name)) || (readOnly && (t.Annotations == nil || !t.Annotations.ReadOnlyHint)) {
			delete(tools, name)
		}
	}
	return tools
}

func selectPlatformTools(tools map[string]*mcp.Tool, query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}
	if tools[query] != nil {
		return []string{query}
	}
	var names []string
	group := query == "base" || query == "browser" || query == "desktop" || query == "drive" || query == "collaboration" || query == "scion"
	for name, tool := range tools {
		if query == platformGroup(name) ||
			query == "scion" && strings.HasPrefix(name, "room_scion_") ||
			!group && (strings.Contains(name, query) || strings.Contains(strings.ToLower(tool.Description), query)) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if !group && len(names) > 8 {
		return names[:8]
	}
	return names
}

func (h *Handler) registerPlatformDiscovery(id string) {
	fields := platformTextFields("query", "operation")
	fields["help"] = map[string]any{"type": "boolean", "description": "Return the exact tool's parameters. For a multi-operation tool, optionally specify operation."}
	h.addAppPlatformTool(id, discoverPlatform, "Find authorized tools by group, name or description. Use an exact name with help=true for parameters.", fields, []string{"query"}, true, func(_ context.Context, _ *mcp.CallToolRequest, args map[string]any) (any, error) {
		catalog := h.platformCatalog(id)
		query := platformText(args, "query")
		if help, _ := args["help"].(bool); help || platformText(args, "operation") != "" {
			tool := catalog[query]
			if tool == nil {
				return nil, fmt.Errorf("use an exact available tool name for help")
			}
			return platformToolHelp(tool, platformText(args, "operation"))
		}
		names := selectPlatformTools(catalog, query)
		if len(names) == 0 {
			return nil, fmt.Errorf("No matching tools are available. Continue with the current toolset.")
		}
		return names, nil
	})
}

// Resumed Codex threads can retain native dynamic tool definitions, and an
// existing MCP client can still have a stale catalog. Filter both at model ingress.
func (h *Handler) filterDisabledResponseTools(id string, body []byte) []byte {
	if h.svc == nil {
		return body
	}
	agent, ok := h.svc.Agent(id)
	if !ok {
		return body
	}
	states, _ := agent.RuntimeOptions[agentruntime.ToolStatesOption].(map[string]any)
	hasDriveTools := bytes.Contains(body, []byte("drive_"))
	if len(states) == 0 && !hasDriveTools {
		return body
	}
	var driveNames map[string]bool
	if hasDriveTools {
		driveNames = make(map[string]bool)
		for _, tool := range enabledDriveTools(agent, readOnlyRuntime(agent.RuntimeKind, agent.RuntimeOptions)) {
			driveNames[tool.name] = true
		}
	}
	var payload map[string]json.RawMessage
	var tools []json.RawMessage
	if json.Unmarshal(body, &payload) != nil || json.Unmarshal(payload["tools"], &tools) != nil {
		return body
	}
	allowed := func(name string) bool {
		if isDriveTool(name) {
			return driveNames[name]
		}
		return agentruntime.ToolEnabled(agent.RuntimeOptions, platformToolControlID(name))
	}
	changed := false
	kept := tools[:0]
	for _, raw := range tools {
		var def struct {
			Name, Type string
			Tools      []json.RawMessage
		}
		if json.Unmarshal(raw, &def) != nil {
			return body
		}
		switch {
		case def.Type == "namespace" && def.Name == "mcp__csgclaw":
			enabled := slices.DeleteFunc(def.Tools, func(raw json.RawMessage) bool {
				var tool struct{ Name string }
				return json.Unmarshal(raw, &tool) == nil && !allowed(tool.Name)
			})
			if len(enabled) != len(def.Tools) {
				changed = true
				if len(enabled) == 0 {
					continue
				}
				var namespace map[string]json.RawMessage
				_ = json.Unmarshal(raw, &namespace)
				namespace["tools"], _ = json.Marshal(enabled)
				raw, _ = json.Marshal(namespace)
			}
		case def.Type == "function":
			if name, found := strings.CutPrefix(def.Name, "mcp__csgclaw__"); found && !allowed(name) {
				changed = true
				continue
			}
			switch def.Name {
			case "csgclaw_publish_file", "csgclaw_upload_file", "csgclaw_generate_image", "csgclaw_generate_video":
				if !allowed(def.Name) {
					changed = true
					continue
				}
			}
		}
		kept = append(kept, raw)
	}
	if !changed {
		return body
	}
	payload["tools"], _ = json.Marshal(kept)
	filtered, _ := json.Marshal(payload)
	return filtered
}

// Keep the complete registry in Codex for native validation, approvals and
// dispatch. Only project the outbound Responses namespace. Recompute selection
// from the current turn and live permissions, never from a cross-turn cache.
func (h *Handler) projectPlatformTools(id string, body []byte) []byte {
	if h.apps == nil || !h.platformDiscovery || !bytes.Contains(body, []byte(discoverPlatform)) {
		return body
	}
	var payload map[string]json.RawMessage
	var tools []map[string]json.RawMessage
	if json.Unmarshal(body, &payload) != nil || json.Unmarshal(payload["tools"], &tools) != nil {
		return body
	}
	for _, tool := range tools {
		if string(tool["type"]) == `"tool_search"` {
			return body
		}
	}
	for _, ns := range tools {
		if string(ns["name"]) != `"mcp__csgclaw"` || string(ns["type"]) != `"namespace"` {
			continue
		}
		var defs []json.RawMessage
		if json.Unmarshal(ns["tools"], &defs) != nil || !bytes.Contains(ns["tools"], []byte(discoverPlatform)) {
			continue
		}
		catalog := h.platformCatalog(id)
		loaded := turnPlatformTools(payload["input"], catalog)
		installed := h.apps.InstalledToolNames(id)
		var keep [][]byte
		deferred := map[string]json.RawMessage{}
		for _, def := range defs {
			var f struct{ Name string }
			if json.Unmarshal(def, &f) != nil {
				return body
			}
			if installed[f.Name] || catalog[f.Name] != nil && platformGroup(f.Name) == "base" {
				keep = append(keep, def)
			} else if catalog[f.Name] != nil {
				deferred[f.Name] = def
			}
		}
		for _, name := range loaded {
			if def := deferred[name]; def != nil {
				keep = append(keep, def)
				delete(deferred, name)
			}
		}
		// Splice only the nested array. Preserve field order and escaping in
		// both the existing prefix and the original function definitions.
		original := ns["tools"]
		if bytes.Count(body, original) != 1 {
			return body
		}
		replacement := append([]byte{'['}, bytes.Join(keep, []byte(","))...)
		return bytes.Replace(body, original, append(replacement, ']'), 1)
	}
	return body
}

// Hints only preload authorized groups. Discovery remains available when a
// prompt uses different vocabulary. Replay calls in order to append new tools.
func turnPlatformTools(raw json.RawMessage, catalog map[string]*mcp.Tool) []string {
	var items []struct {
		Role, Type, Namespace, Name string
		Arguments, Content          json.RawMessage
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var loaded []string
	start := 0
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Role != "user" {
			continue
		}
		start = i + 1
		var parts []struct{ Text string }
		if json.Unmarshal(items[i].Content, &parts) != nil {
			var text string
			_ = json.Unmarshal(items[i].Content, &text)
			parts = append(parts, struct{ Text string }{text})
		}
		hints := map[string]bool{}
		for _, part := range parts {
			text := strings.ToLower(part.Text)
			for _, word := range strings.FieldsFunc(text, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
				hints[word] = true
			}
			if strings.Contains(text, "scion") {
				hints["scion"] = true
			}
			if strings.Contains(text, "云盘") {
				hints["drive"] = true
			}
			if strings.Contains(text, "浏览器") || strings.Contains(text, "网页截图") || strings.Contains(text, "打开网页") {
				hints["browser"] = true
			}
			if strings.Contains(text, "桌面") || strings.Contains(text, "电脑") {
				hints["desktop"] = true
			}
			if strings.Contains(text, "群聊") || strings.Contains(text, "群成员") || strings.Contains(text, "未读") {
				hints["room"] = true
			}
			if strings.Contains(text, "智能体") {
				hints["agents"] = true
			}
			if strings.Contains(text, "任务") {
				hints["task"] = true
			}
		}
		for name := range catalog {
			if preloadPlatformTool(name, hints) {
				loaded = append(loaded, name)
			}
		}
		slices.Sort(loaded)
		break
	}
	for _, item := range items[start:] {
		if item.Type != "function_call" || item.Namespace != "mcp__csgclaw" || item.Name != discoverPlatform {
			continue
		}
		var arguments string
		var args struct{ Query string }
		if json.Unmarshal(item.Arguments, &arguments) == nil && json.Unmarshal([]byte(arguments), &args) == nil {
			loaded = append(loaded, selectPlatformTools(catalog, args.Query)...)
		}
	}
	return loaded
}

// Only names from the current, permission-filtered catalog reach this helper.
// Keep discovery available for ambiguous requests and subsequent tool calls.
func preloadPlatformTool(name string, hints map[string]bool) bool {
	if hints[name] || hints["mcp__csgclaw__"+name] {
		return true
	}
	switch {
	case strings.HasPrefix(name, "room_scion_"):
		return hints["scion"]
	case isDriveTool(name):
		return hints["drive"]
	case platformGroup(name) == "browser":
		return hints["browser"]
	case platformGroup(name) == "desktop":
		return hints["desktop"]
	case strings.HasPrefix(name, "room_task"):
		return hints["task"] || hints["tasks"]
	case name == "rooms_list" || name == "room_get" || name == "participants_list" || strings.HasPrefix(name, "messages_"):
		return hints["room"] || hints["rooms"] || hints["unread"]
	case name == "agents_get" || name == "agents_list":
		return hints["agent"] || hints["agents"]
	default:
		return false
	}
}
