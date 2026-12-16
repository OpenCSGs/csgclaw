package team

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"csgclaw/cli/command"
	"csgclaw/internal/apitypes"
)

type cmd struct{}

func NewCmd() command.Command {
	return cmd{}
}

func (cmd) Name() string {
	return "team"
}

func (cmd) Summary() string {
	return "Manage agent teams."
}

func (c cmd) Run(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	if len(args) == 0 {
		c.usage(run)
		return flag.ErrHelp
	}
	if command.IsHelpArg(args[0]) {
		c.usage(run)
		return flag.ErrHelp
	}

	switch args[0] {
	case "list":
		return c.runList(ctx, run, args[1:], globals)
	case "create":
		return c.runCreate(ctx, run, args[1:], globals)
	case "get", "update", "delete":
		return c.runManage(ctx, run, args[0], args[1:], globals)
	case "approval":
		return c.runApproval(ctx, run, args[1:], globals)
	default:
		c.usage(run)
		return fmt.Errorf("unknown team subcommand %q", args[0])
	}
}

func (c cmd) usage(run *command.Context) {
	run.UsageCommandGroup(c, run.Program+" team <subcommand> [flags]", []string{
		"list                        List teams",
		"create                      Create a reusable agent team",
		"get --id ID                 Show a team",
		"update --id ID              Update team details or membership",
		"delete --id ID              Delete a team after confirmation",
		"approval list               List approvals for a team",
		"approval create             Create an approval request",
		"approval resolve            Resolve an approval request",
	})
}

func (c cmd) runList(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team list", run.Program+" team list", "List teams.")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team list does not accept positional arguments")
	}
	items, err := run.APIClient(globals).ListTeams(ctx)
	if err != nil {
		return err
	}
	return command.RenderTeams(globals.Output, run.Stdout, items)
}

func (c cmd) runCreate(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team create", run.Program+" team create [flags]", "Create a reusable agent team.")
	title := fs.String("title", "", "team title")
	description := fs.String("description", "", "team description")
	guide := fs.String("guide", "", "team collaboration guide")
	leadAgentID := fs.String("lead-agent-id", "", "lead agent id")
	memberAgentIDs := fs.String("member-agent-ids", "", "comma-separated worker agent ids")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team create does not accept positional arguments")
	}
	if *leadAgentID == "" {
		return fmt.Errorf("lead_agent_id is required")
	}
	req := apitypes.CreateTeamRequest{
		Title:              *title,
		Description:        *description,
		CollaborationGuide: *guide,
		LeadAgentID:        *leadAgentID,
		MemberAgentIDs:     command.ParseCSV(*memberAgentIDs),
	}
	item, err := run.APIClient(globals).CreateTeam(ctx, req)
	if err != nil {
		return err
	}
	return command.RenderTeams(globals.Output, run.Stdout, []apitypes.Team{item})
}

func (c cmd) runApproval(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	if len(args) == 0 || command.IsHelpArg(args[0]) {
		run.UsageCommandGroup(subcommandGroup("team approval", "Manage team approvals."), run.Program+" team approval <subcommand> [flags]", []string{
			"list                        List approvals for a team",
			"create                      Create an approval request",
			"resolve                     Resolve an approval request",
		})
		return flag.ErrHelp
	}
	switch args[0] {
	case "list":
		return c.runApprovalList(ctx, run, args[1:], globals)
	case "create":
		return c.runApprovalCreate(ctx, run, args[1:], globals)
	case "resolve":
		return c.runApprovalResolve(ctx, run, args[1:], globals)
	default:
		return fmt.Errorf("unknown team approval subcommand %q", args[0])
	}
}

func (c cmd) runApprovalList(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team approval list", run.Program+" team approval list --team <id>", "List approvals for a team.")
	teamID := fs.String("team", "", "team id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team approval list does not accept positional arguments")
	}
	if *teamID == "" {
		return fmt.Errorf("team is required")
	}
	items, err := run.APIClient(globals).ListTeamApprovals(ctx, *teamID)
	if err != nil {
		return err
	}
	return command.RenderTeamApprovals(globals.Output, run.Stdout, items)
}

func (c cmd) runApprovalCreate(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team approval create", run.Program+" team approval create --team <id> --requested-by <participant> --kind <kind> --summary <text>", "Create an approval request.")
	teamID := fs.String("team", "", "team id")
	taskID := fs.String("task-id", "", "task id")
	requestedBy := fs.String("requested-by", "", "requesting participant id")
	approverID := fs.String("approver-id", "", "approver participant id")
	kind := fs.String("kind", "", "approval kind")
	summary := fs.String("summary", "", "approval summary")
	payload := fs.String("payload", "", "approval payload")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team approval create does not accept positional arguments")
	}
	if *teamID == "" || *requestedBy == "" || *kind == "" || *summary == "" {
		return fmt.Errorf("team, requested_by, kind, and summary are required")
	}
	item, err := run.APIClient(globals).CreateTeamApproval(ctx, *teamID, apitypes.CreateTeamApprovalRequest{
		TaskID:      *taskID,
		RequestedBy: *requestedBy,
		ApproverID:  *approverID,
		Kind:        *kind,
		Summary:     *summary,
		Payload:     *payload,
	})
	if err != nil {
		return err
	}
	return command.RenderTeamApprovals(globals.Output, run.Stdout, []apitypes.TeamApproval{item})
}

func (c cmd) runApprovalResolve(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team approval resolve", run.Program+" team approval resolve --team <id> --approval <id> --status <status>", "Resolve an approval request.")
	teamID := fs.String("team", "", "team id")
	approvalID := fs.String("approval", "", "approval id")
	approverID := fs.String("approver-id", "", "approver participant id")
	status := fs.String("status", "", "approval status")
	reason := fs.String("reason", "", "resolution reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team approval resolve does not accept positional arguments")
	}
	if *teamID == "" || *approvalID == "" || *status == "" {
		return fmt.Errorf("team, approval, and status are required")
	}
	item, err := run.APIClient(globals).ResolveTeamApproval(ctx, *teamID, *approvalID, apitypes.ResolveTeamApprovalRequest{
		ApproverID: *approverID,
		Status:     *status,
		Reason:     *reason,
	})
	if err != nil {
		return err
	}
	return command.RenderTeamApprovals(globals.Output, run.Stdout, []apitypes.TeamApproval{item})
}

type commandGroup struct {
	name    string
	summary string
}

func subcommandGroup(name, summary string) commandGroup {
	return commandGroup{name: name, summary: summary}
}

func (g commandGroup) Name() string    { return g.name }
func (g commandGroup) Summary() string { return g.summary }
func (g commandGroup) Run(context.Context, *command.Context, []string, command.GlobalOptions) error {
	return flag.ErrHelp
}

func (c cmd) runManage(ctx context.Context, run *command.Context, action string, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team "+action, run.Program+" team "+action+" --id ID [flags]", "Manage a team.")
	id := fs.String("id", "", "team ID")
	var confirmation command.DeletionConfirmation
	if action == "delete" {
		confirmation = command.AddDeletionConfirmation(fs)
	}
	changes := make(map[string]any)
	if action == "update" {
		for _, field := range []struct{ flag, key, description string }{
			{"title", "title", "new team title"},
			{"description", "description", "new team description"},
			{"guide", "collaboration_guide", "new team collaboration guide"},
			{"lead-agent-id", "lead_agent_id", "new lead Agent ID"},
		} {
			fs.Func(field.flag, field.description, func(value string) error { changes[field.key] = value; return nil })
		}
		fs.Func("member-agent-ids", "replace membership with these comma-separated Agent IDs; an empty value clears it", func(value string) error {
			ids := command.ParseCSV(value)
			if ids == nil {
				ids = []string{}
			}
			changes["member_agent_ids"] = ids
			return nil
		})
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	*id = strings.TrimSpace(*id)
	if *id == "" || fs.NArg() != 0 {
		return fmt.Errorf("team %s requires --id", action)
	}
	path := "/api/v1/teams/" + url.PathEscape(*id)
	client := run.APIClient(globals)
	switch action {
	case "get":
		var result json.RawMessage
		if err := client.GetJSON(ctx, path, &result); err != nil {
			return err
		}
		return command.WriteJSON(run.Stdout, result)
	case "update":
		if len(changes) == 0 {
			return fmt.Errorf("specify at least one team field to update")
		}
		var result apitypes.Team
		if err := client.DoJSON(ctx, http.MethodPatch, path, changes, &result); err != nil {
			return err
		}
		return command.RenderTeams(globals.Output, run.Stdout, []apitypes.Team{result})
	default:
		if confirmation.Requested() {
			var result apitypes.Team
			if err := client.GetJSON(ctx, path, &result); err != nil {
				return err
			}
			return confirmation.Request(run.Stdout, "team", *id, result.Title)
		}
		if err := confirmation.Delete(ctx, client, path, *id); err != nil {
			return err
		}
		return command.RenderAction(globals.Output, run.Stdout, command.ActionResult{Command: "team", Action: "delete", Status: "deleted", ID: *id, Message: "Team deleted."})
	}
}
