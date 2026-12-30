package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"csgclaw/internal/im"
	"csgclaw/internal/scion/native"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scionMCPRequest struct {
	name, query string
	names       []string
	mentionIDs  []string
	sourceID    string
	arguments   json.RawMessage
	readOnly    bool
}

// The platform registry is shared by all of an Agent's conversations. Resolve
// Scion's catalog and credentials only after the runtime has bound the turn.
func (h *Handler) registerScionMCPTools(agentID string) {
	h.registerScionPeopleTool(agentID)
	lookup := platformTextFields("room_id", "name", "query", "operation")
	lookup["names"] = map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "uniqueItems": true,
		"items": map[string]any{"type": "string", "minLength": 1}, "description": "Look up several native Scion schemas together. Unavailable entries are null."}
	h.addAppPlatformTool(agentID, "room_scion_tools",
		"Discover live Scion tools by query or get schemas by name or names. For native schemas omit operation. For room tools supply name and operation.",
		lookup, nil, true,
		func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (any, error) {
			return h.scionTools(ctx, agentID, args)
		})

	readOnly := h.connectorReadOnlyAgent(agentID)
	fields := platformTextFields("room_id")
	fields["source_message_id"] = map[string]any{"type": "string", "description": "Supplied by the active turn for issue creation and comments."}
	fields["mention_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "minLength": 1}, "uniqueItems": true, "description": "For issue_comment or review_comment only. Notify these active room Agents from the saved comment. Omit for passive comments. No extra message_send."}
	addScionNativeFields(fields)
	h.addAppPlatformTool(agentID, "room_scion_call",
		"Call a native remote Scion tool with its original arguments. Use for mutations such as multi-file commit and review_create. For read-only tools use room_scion_inspect operation=native. No checkout or issue required. Check room_scion_tools for live schemas.",
		fields, []string{"name", "arguments"}, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (any, error) {
			return h.callScionTool(ctx, agentID, req, args, readOnly)
		})
}

func addScionNativeFields(fields map[string]any) {
	fields["name"] = map[string]any{"type": "string", "description": "Native Scion tool name from room_scion_tools."}
	fields["arguments"] = map[string]any{"type": "object", "additionalProperties": true, "description": "The native arguments object from room_scion_tools, or {} for no arguments."}
}

func (h *Handler) callScionTool(ctx context.Context, agentID string, req *mcp.CallToolRequest, args map[string]any, readOnly bool) (any, error) {
	if strings.HasPrefix(platformText(args, "name"), "room_scion_") {
		return nil, errors.New("call room tools directly. For native tools supply their Scion name")
	}
	// Preserve nested arguments and integers beyond float64 precision.
	var raw struct {
		Arguments  json.RawMessage
		MentionIDs []string `json:"mention_ids"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &raw); err != nil || len(raw.Arguments) == 0 || platformText(args, "name") == "" {
		return nil, errors.New("provide a Scion tool name and arguments object")
	}
	return h.scionMCP(ctx, agentID, platformText(args, "room_id"), scionMCPRequest{
		name: platformText(args, "name"), arguments: raw.Arguments, mentionIDs: raw.MentionIDs, readOnly: readOnly, sourceID: platformText(args, "source_message_id"),
	})
}

func (h *Handler) scionTools(ctx context.Context, agentID string, args map[string]any) (any, error) {
	roomID := platformText(args, "room_id")
	room, err := h.scionConversationRoom(roomID, h.agentPlatformParticipant(agentID), true)
	if err != nil {
		return nil, err
	}
	name, query := platformText(args, "name"), strings.ToLower(platformText(args, "query"))
	operation := platformText(args, "operation")
	if raw, ok := args["names"]; ok {
		var names []string
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &names) != nil || len(names) < 1 || len(names) > 8 || name != "" || query != "" || operation != "" {
			return nil, errors.New("provide names alone for up to eight native schemas")
		}
		return h.scionMCP(ctx, agentID, roomID, scionMCPRequest{names: names})
	}
	if operation != "" && name != "" && !strings.HasPrefix(name, "room_scion_") {
		return nil, errors.New("for a native Scion schema provide name alone. Omit operation")
	}
	if operation != "" && name == "" {
		return nil, errors.New("provide name with operation, e.g. name=room_scion_work, operation=create")
	}
	var local []string
	for key, tool := range h.platformCatalog(agentID) {
		if !strings.HasPrefix(key, "room_scion_") || key == "room_scion_remote" && !usesRepositoryScionIssues(room) {
			continue
		}
		if key == name {
			return platformToolHelp(tool, operation)
		}
		if name == "" && strings.Contains(strings.ToLower(key+" "+tool.Description), query) {
			local = append(local, key)
		}
	}
	if strings.HasPrefix(name, "room_scion_") || operation != "" {
		return nil, errors.New("room tool unavailable. List available tools with room_scion_tools")
	}
	if name == "" && strings.HasPrefix(query, "room_scion_") {
		slices.Sort(local)
		return local, nil
	}
	result, err := h.scionMCP(ctx, agentID, roomID, scionMCPRequest{name: name, query: query})
	if err != nil || name != "" {
		return result, err
	}
	names := append(local, result.([]string)...)
	slices.Sort(names)
	return slices.Compact(names), nil
}

func (h *Handler) scionMCP(ctx context.Context, agentID, roomID string, in scionMCPRequest) (any, error) {
	actor := h.agentPlatformParticipant(agentID)
	room, err := h.scionConversationRoom(roomID, actor, true)
	if err != nil {
		return nil, err
	}
	if !usesScionAgentIdentity(room) {
		return nil, errors.New("a bound Scion Agent identity is required")
	}
	client, err := h.connectScionAsAgent(ctx, room, actor)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	grant, ok := client.(scionAgentSession)
	if !ok {
		return nil, errors.New("Scion delegated session unavailable")
	}
	session, ok := grant.scionClient.(scionSession)
	if !ok {
		return nil, errors.New("Scion MCP session unavailable")
	}
	readOnly := in.readOnly || grant.readOnly || h.connectorReadOnlyAgent(agentID) || (!room.IsDirect && !room.IsScion())
	catalog := native.Catalog{Session: session.ClientSession, ReadOnly: readOnly, Exclude: managedScionLease}
	if in.arguments == nil && in.name == "" && len(in.names) == 0 {
		names, err := catalog.Search(ctx, in.query)
		if err != nil {
			return nil, scionCallError("tools/list", nil, err)
		}
		return names, nil
	}
	if in.arguments == nil || readOnly {
		names := in.names
		if in.name != "" {
			names = []string{in.name}
		}
		tools, err := catalog.Lookup(ctx, names...)
		if err != nil {
			return nil, scionCallError("tools/list", nil, err)
		}
		if in.name == "" {
			return tools, nil
		}
		if tools[in.name] == nil {
			return nil, errors.New("Scion tool unavailable for this Agent. Check room_scion_tools")
		}
		if in.arguments == nil {
			return tools[in.name], nil
		}
	}
	// Writable sessions go straight to tools/call. Leave unknown fields, schema
	// validation, permissions and the successful response with Scion.
	if err := h.checkScionNativeWrite(ctx, session, room, in); err != nil {
		return nil, err
	}
	if in.name == "issue_comment" {
		var args struct{ Number int }
		if json.Unmarshal(in.arguments, &args) == nil {
			if err := checkScionCommentTarget(room, in.sourceID, h.im.ResolveUserID(actor), args.Number); err != nil {
				return nil, err
			}
		}
	}
	var targets []im.User
	if len(in.mentionIDs) > 0 {
		if readOnly || !room.IsScion() || (in.name != "issue_comment" && in.name != "review_comment") {
			return nil, errors.New("mention_ids requires an issue_comment or review_comment in a Scion room")
		}
		targets, err = h.scionCommentTargets(room, h.im.ResolveUserID(actor), in.mentionIDs)
		if err != nil {
			return nil, err
		}
	}
	result, err := session.callNative(ctx, in.name, in.arguments)
	if err != nil {
		return nil, err
	}
	if err := h.observeScionNative(ctx, session, room, actor, in, result, targets); err != nil {
		return nil, err
	}
	return result, nil
}
