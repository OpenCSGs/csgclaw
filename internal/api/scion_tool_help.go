package api

import (
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scionOperation struct {
	required, optional string
	usage              string
}

// The same operation list drives the MCP enum and the on-demand help.
var scionOperations = map[string]map[string]scionOperation{
	"room_scion_inspect": {
		"repository": {"", "branch", "Check the repository and branch revision."},
		"issues":     {"", "scope", "List issues and dependencies."},
		"issue":      {"number", "", "Read an issue and its comments."},
		"list":       {"", "path revision", "Omit path for the repository root."},
		"read":       {"path", "revision start_line start_column limit", "Read a file. Continue with the returned revision and next page coordinates."},
		"flow":       {"", "", "Check the room's configured workflow."},
	},
	"room_scion_work": {
		"create": {"title", "kind body acceptance parent blocked_by owner_id path flow_stage",
			"Create or reuse an epic first for multiple deliverables. Set parent on each child and blocked_by for prerequisites. In a flow, set path and flow_stage. Otherwise list files at delivery."},
		"assign":   {"number owner_id", "content restart", "Assign a room Agent. For active work, give the next action in content. Use restart only for an explicit restart with the same Agent."},
		"comment":  {"number body", "mention_ids reply_to_comment_id comment_kind revision", "Use comment_kind and the exact revision. For accepted or changes_requested, include mention_ids to notify the coordinator or original developer. Retry a failed notice with the same recipients. Keep delivery evidence free of mentions."},
		"claim":    {"number", "target confirm_target", "Claim ready work. The review target defaults to the existing target or repository default."},
		"resume":   {"number", "review_number", "Resume a submitted review as its original author."},
		"progress": {"number stage progress", "", "Record progress on the active claim."},
		"deliver": {"number", "workspace_files workspace_subdir path content branch revision outcome review_number confirm_no_review",
			"Use workspace_files and the base revision, path and content for one text file, or branch and full revision for published code. Check workspace_commit and workspace_review. For review, testing or rework, send each handoff before closure."},
		"release":        {"number", "", "Release unfinished work."},
		"cancel":         {"", "number all source_message_id", "For a human stop request, use number for one issue, number and all=true for an epic, or all=true for the requested set. Leaves issues open."},
		"close":          {"", "number all close_reason review_number", "Use number for accepted work. For explicit human abandonment use close_reason=not_planned with number or all=true."},
		"open_review":    {"number", "review_number", "Retrieve or open a review for a confirmed delivery."},
		"review_status":  {"number", "review_number", "Check the current review head and state."},
		"merge_review":   {"number", "review_number revision", "Verify the review and pass its full head revision before merging."},
		"report":         {"number body", "review_number outcome", "Report the verified result or blocker to the requester."},
		"review_comment": {"review_number body", "reply_to_comment_id mention_ids", "Comment on a review or reply to a thread."},
	},
}

func scionOperationNames(name string) []string {
	var names []string
	for op := range scionOperations[name] {
		names = append(names, op)
	}
	slices.Sort(names)
	return names
}

func checkScionOperation(name string, args map[string]any) error {
	operation := platformText(args, "operation")
	op := scionOperations[name][operation]
	var missing []string
	for _, key := range strings.Fields(op.required) {
		if _, ok := args[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s operation=%s requires %s", name, operation, strings.Join(missing, ", "))
	}
	if operation == "cancel" && args["number"] == nil && args["all"] != true {
		return fmt.Errorf("%s operation=cancel requires number or all=true. %s", name, op.usage)
	}
	return nil
}

func platformToolHelp(tool *mcp.Tool, operation string) (any, error) {
	if operation == "" {
		return tool, nil
	}
	op, ok := scionOperations[tool.Name][operation]
	if !ok {
		return nil, fmt.Errorf("check %s help for available operations", tool.Name)
	}
	// Project the actual registered field definitions, including types and
	// constraints, so help never needs its own copy of the argument schema.
	schema, _ := tool.InputSchema.(map[string]any)
	properties, _ := schema["properties"].(map[string]any)
	required := append([]string{"room_id", "operation"}, strings.Fields(op.required)...)
	fields := map[string]any{}
	for _, key := range append(slices.Clone(required), strings.Fields(op.optional)...) {
		if _, ok := properties[key]; !ok {
			return nil, fmt.Errorf("tool help unavailable for %s", tool.Name)
		}
		fields[key] = properties[key]
	}
	fields["operation"] = map[string]any{"type": "string", "const": operation}
	input := map[string]any{
		"type": "object", "required": required, "properties": fields, "additionalProperties": false,
	}
	if operation == "cancel" {
		input["anyOf"] = []map[string]any{
			{"required": []string{"number"}},
			{"required": []string{"all"}, "properties": map[string]any{"all": map[string]any{"const": true}}},
		}
	}
	return map[string]any{"name": tool.Name, "description": op.usage, "inputSchema": input}, nil
}
