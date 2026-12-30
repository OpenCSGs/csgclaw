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
		"native":     {"name arguments", "", "Pass a read-only native tool such as grep or review_diff. The current server must mark it read-only."},
		"repository": {"", "branch", "Check the repository and branch revision."},
		"issues":     {"", "scope", "List issues and dependencies."},
		"issue":      {"number", "", "Read an issue and its comments."},
		"list":       {"", "path revision branch", "Omit path for the repository root."},
		"read":       {"", "path revision branch start_line start_column limit requests", "Read one path or parallel excerpts in requests. Supply a full revision or branch. Use the returned revision and page coordinates to continue."},
		"flow":       {"", "", "Check the room's configured workflow."},
	},
	"room_scion_work": {
		"prepare":        {"", "branch target number revision review_number review_revision detached", "Only for local execution or substantial edits. Reuse an existing copy or pin the published task branch with revision. For QA set detached=true and revision, optionally review_number."},
		"status":         {"", "branch number detached revision", "Inspect base, pending local head and changed files of your copy."},
		"diff":           {"", "branch number detached revision", "Inspect local uncommitted changes."},
		"commit":         {"paths title", "branch number", "Create a pending local commit with an explicit list of changed files."},
		"sync":           {"", "branch number", "Rebase pending work on the current task branch. Preserve edits and retest."},
		"publish":        {"revision", "branch number", "Publish the pending head to its task branch only. Confirm published before sharing it. Keeps any claim active."},
		"checkpoint":     {"number branch revision", "progress stage", "Optionally record the published version on a claimed issue without ending work."},
		"publish_review": {"number branch revision", "review_number", "Stage a claimed issue for testing without releasing the claim. For independent reviews use native review_create or review_push."},
		"submit":         {"number branch revision", "progress review_number confirm_no_review", "Submit an active claim for review using the published version. Reuses a staged review."},

		"handoff": {"mention_ids body", "number next_issue branch revision review_number review_revision", "For first dispatch of a ready issue, use number, mention_ids and body only. Put the starting branch or base in body. Use revision for a confirmed delivery, a published branch or a review. Retry only failed recipients."},

		"create": {"title", "kind body acceptance parent blocked_by owner_id path flow_stage",
			"Use parent for an optional epic and blocked_by for real dependencies. In a flow, set path and flow_stage. Otherwise list files at delivery."},
		"assign":   {"number owner_id", "content restart", "Set the owner. Use handoff for initial dispatch when ready. For active work, give the next action in content. Use restart only for an explicit restart with the same Agent."},
		"comment":  {"number body", "mention_ids reply_to_comment_id comment_kind revision", "Use comment_kind and the exact revision. For accepted or changes_requested, include mention_ids to notify the coordinator or original developer. Retry a failed notice with the same recipients. Keep delivery evidence free of mentions."},
		"claim":    {"number", "target confirm_target revision review_number confirm_no_review branch", "Claim ready work. The review target defaults to the existing target or repository default."},
		"resume":   {"number", "review_number", "Resume a submitted review as its original author."},
		"progress": {"number stage progress", "", "Record progress on the active claim."},
		"deliver": {"number", "workspace_files workspace_subdir path content branch revision outcome review_number confirm_no_review",
			"Use workspace_files and the base revision, path and content for one text file, or branch and full revision for published code. Check workspace_commit, workspace_review and workspace_follow_ups. Delivery requests verification automatically in a room without a flow. Leave closure to the notified verifier unless authorized to self-accept. Do not duplicate sent notices."},
		"release": {"number", "", "Release unfinished work."},
		"cancel":  {"", "number all source_message_id", "For a human stop request, use number for one issue, number and all=true for an epic, or all=true for the requested set. Leaves issues open."},
		"close":   {"", "number all close_reason review_number revision review_revision", "Use number for accepted work. Check workspace_follow_ups for newly ready tasks. For explicit human abandonment use close_reason=not_planned with number or all=true."},

		"open_review":      {"number", "review_number", "Find or open the review for an issue delivery."},
		"review_status":    {"number", "review_number", "Check a tracked delivery and its current revision. For independent reviews use native review_get."},
		"confirm_revision": {"number review_number review_revision revision body", "", "Coordinator only. Confirm a changed review after rechecking the new diff, testing and collecting required approvals. Include evidence in body."},
		"merge_review":     {"number", "review_number review_revision revision", "Check the tracked delivery and approvals before merging. For standalone reviews use native review_land."},
		"report":           {"body", "number review_number outcome", "Coordinator only. Notify the original requester in main chat. Without a flow use outcome=summary or needs_attention without a number for an overall result or decision. Include number for tracked delivery checks."},
		"review_comment":   {"review_number body", "reply_to_comment_id mention_ids", "Comment on a review or reply to a thread."},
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
	if operation == "read" && (args["requests"] == nil) == (args["path"] == nil) {
		return fmt.Errorf("read requires a single path or an array of requests")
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
	if operation == "read" {
		input["oneOf"] = []map[string]any{{"required": []string{"path"}}, {"required": []string{"requests"}}}
	}
	if operation == "cancel" {
		input["anyOf"] = []map[string]any{
			{"required": []string{"number"}},
			{"required": []string{"all"}, "properties": map[string]any{"all": map[string]any{"const": true}}},
		}
	}
	return map[string]any{"name": tool.Name, "description": op.usage, "inputSchema": input}, nil
}
