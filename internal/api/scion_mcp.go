package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scionMCPRequest struct {
	name, query string
	sourceID    string
	arguments   json.RawMessage
	readOnly    bool
}

// The platform registry is shared by all of an Agent's conversations. Resolve
// Scion's catalog and credentials only after the runtime has bound the turn.
func (h *Handler) registerScionMCPTools(agentID string) {
	h.registerScionPeopleTool(agentID)
	h.addAppPlatformTool(agentID, "room_scion_tools",
		"List available room and native Scion tools, search with query, or get parameters with name. For room_scion_work or room_scion_inspect, add operation for focused help. Call room tools directly and native tools via room_scion_call.",
		platformTextFields("room_id", "name", "query", "operation"), nil, true,
		func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (any, error) {
			return h.scionTools(ctx, agentID, args)
		})

	readOnly := h.connectorReadOnlyAgent(agentID)
	fields := platformTextFields("room_id", "name")
	fields["source_message_id"] = map[string]any{"type": "string", "description": "Supplied by the active turn for issue creation."}
	fields["arguments"] = map[string]any{"type": "object", "additionalProperties": true, "description": "The native arguments object from room_scion_tools, or {} for no arguments."}
	h.addAppPlatformTool(agentID, "room_scion_call",
		"Call a native Scion tool by name and arguments. Get its schema with room_scion_tools. Use issue_update for metadata. Use room_scion_work for room tasks, including creation, assignment, claims, delivery and closure.",
		fields, []string{"name", "arguments"}, readOnly,
		func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (any, error) {
			// Preserve nested arguments and integers beyond float64 precision.
			var raw struct{ Arguments json.RawMessage }
			if err := json.Unmarshal(req.Params.Arguments, &raw); err != nil || len(raw.Arguments) == 0 || platformText(args, "name") == "" {
				return nil, errors.New("provide a Scion tool name and arguments object")
			}
			return h.scionMCP(ctx, agentID, platformText(args, "room_id"), scionMCPRequest{
				name: platformText(args, "name"), arguments: raw.Arguments, readOnly: readOnly, sourceID: platformText(args, "source_message_id"),
			})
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
	if in.arguments == nil || readOnly {
		// The SDK follows nextCursor. Never share an authorization decision
		// across rooms, identities, catalog changes or permission changes.
		names := []string{}
		query := strings.ToLower(in.query)
		for tool, err := range session.Tools(ctx, nil) {
			if err != nil {
				return nil, scionCallError("tools/list", nil, err)
			}
			if readOnly && (tool.Annotations == nil || !tool.Annotations.ReadOnlyHint) {
				continue
			}
			if in.name == "" {
				if query == "" || strings.Contains(strings.ToLower(tool.Name+" "+tool.Description), query) {
					names = append(names, tool.Name)
				}
			} else if tool.Name == in.name {
				if in.arguments == nil {
					return tool, nil
				}
				return in.call(ctx, session)
			}
		}
		if in.name != "" {
			return nil, errors.New("Scion tool unavailable for this Agent. Check room_scion_tools")
		}
		slices.Sort(names)
		return names, nil
	}
	// A writable session delegates tool resolution and authorization directly
	// to Scion, without fetching the entire catalog before every operation.
	result, err := in.call(ctx, session)
	if err == nil && in.name == "issue_create" && usesRepositoryScionIssues(room) && in.sourceID != "" &&
		h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
		// Native creation can be used as a fallback. Keep the confirmed
		// child in the original topic so later group actions include it.
		var issue scionIssue
		raw, marshalErr := json.Marshal(result.StructuredContent)
		if marshalErr == nil && json.Unmarshal(raw, &issue) == nil && issue.Parent > 0 && issue.Number > 0 &&
			issue.State == "open" && scionIdentityRepoKey(issue.Repository) == scionIdentityRepoKey(room.ScionRepository) {
			if err := h.im.LinkScionIssue(room.ID, issue.Number, in.sourceID, 0); err != nil {
				return nil, fmt.Errorf("issue #%d was created but could not be linked to this room. Inspect it before retrying", issue.Number)
			}
			h.scionIssueEvent(room, actor, issue.Number, "created", "", issue.Title, "")
		}
	}
	if err == nil && (in.name == "issue_comment" || in.name == "review_comment") {
		// Native comments can include file positions and other arguments not
		// covered by room_scion_work. Use the confirmed ID for the room link.
		var input struct{ Number int }
		var comment scionComment
		raw, marshalErr := json.Marshal(result.StructuredContent)
		if marshalErr == nil && json.Unmarshal(in.arguments, &input) == nil && input.Number > 0 &&
			json.Unmarshal(raw, &comment) == nil && comment.ID > 0 {
			if eventErr := h.recordScionComment(room, h.im.ResolveUserID(actor), input.Number, comment, nil, in.name == "review_comment"); eventErr != nil {
				slog.Warn("could not record Scion comment event", "room", room.ID, "number", input.Number, "comment", comment.ID)
			}
		}
	}
	return result, err
}

func (in scionMCPRequest) call(ctx context.Context, session scionSession) (*mcp.CallToolResult, error) {
	if in.name == "issue_update" {
		var change struct {
			State       string
			CloseReason string `json:"close_reason"`
		}
		if json.Unmarshal(in.arguments, &change) != nil || strings.EqualFold(strings.TrimSpace(change.State), "closed") || change.CloseReason != "" {
			return nil, errors.New("use room_scion_work close so the room can verify acceptance or the human cancellation request")
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: in.name, Arguments: in.arguments})
	if err != nil || result == nil || result.IsError {
		return nil, scionCallError(in.name, result, err)
	}
	if in.name == "issue_update" {
		if err := in.verifyAssignees(ctx, session); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Native issue_update replaces the whole assignee list. Verify the persisted
// result independently: a successful RPC alone must not become a success report.
func (in scionMCPRequest) verifyAssignees(ctx context.Context, session scionSession) error {
	var args map[string]json.RawMessage
	if json.Unmarshal(in.arguments, &args) != nil {
		return errors.New("invalid Scion issue update arguments")
	}
	raw, changed := args["assignees"]
	if !changed {
		return nil
	}
	const unconfirmed = "Scion issue_update was accepted but the requested assignees were not confirmed. Inspect issue_get before retrying; do not repeat the write blindly"
	var expected []string
	if json.Unmarshal(raw, &expected) != nil {
		return errors.New(unconfirmed)
	}
	read := map[string]json.RawMessage{"number": args["number"]}
	if org, ok := args["org"]; ok {
		read["org"] = org
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "issue_get", Arguments: read})
	if err != nil || result == nil || result.IsError {
		return errors.New(unconfirmed)
	}
	data, err := json.Marshal(result.StructuredContent)
	var actual struct {
		Assignees *[]string `json:"assignees"`
	}
	if err != nil || json.Unmarshal(data, &actual) != nil || actual.Assignees == nil {
		return errors.New(unconfirmed)
	}
	// Order is irrelevant; adding/removing people must preserve every other
	// assignee in the list the caller constructed from the current issue.
	want, got := slices.Clone(expected), slices.Clone(*actual.Assignees)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(slices.Compact(want), slices.Compact(got)) {
		return errors.New(unconfirmed)
	}
	return nil
}
