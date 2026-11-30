package team

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"csgclaw/cli/command"
	"csgclaw/internal/apitypes"
	teampkg "csgclaw/internal/team"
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
	case "task":
		return c.runTask(ctx, run, args[1:], globals)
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
		"task list                   List tasks for a team",
		"task create-batch           Create tasks from JSON or direct flags",
		"task plan                   Plan child tasks for a parent task",
		"task start                  Start a parent task and dispatch ready subtasks",
		"task claim-next             Claim the next available task",
		"task update                 Update a task status",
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

func (c cmd) runTask(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	if len(args) == 0 || command.IsHelpArg(args[0]) {
		run.UsageCommandGroup(subcommandGroup("team task", "Manage team tasks."), run.Program+" team task <subcommand> [flags]", []string{
			"list                        List tasks for a team",
			"create-batch                Create tasks from JSON or direct flags",
			"plan                        Plan child tasks for a parent task",
			"start                       Start a parent task and dispatch ready subtasks",
			"assign                      Reassign a task to a worker",
			"claim                       Claim a specific task",
			"claim-next                  Claim the next available task",
			"update                      Update a task status",
		})
		return flag.ErrHelp
	}
	switch args[0] {
	case "list":
		return c.runTaskList(ctx, run, args[1:], globals)
	case "create-batch":
		return c.runTaskCreateBatch(ctx, run, args[1:], globals)
	case "plan":
		return c.runTaskPlan(ctx, run, args[1:], globals)
	case "start":
		return c.runTaskStart(ctx, run, args[1:], globals)
	case "assign":
		return c.runTaskAssign(ctx, run, args[1:], globals)
	case "claim":
		return c.runTaskClaim(ctx, run, args[1:], globals)
	case "claim-next":
		return c.runTaskClaimNext(ctx, run, args[1:], globals)
	case "update":
		return c.runTaskUpdate(ctx, run, args[1:], globals)
	default:
		return fmt.Errorf("unknown team task subcommand %q", args[0])
	}
}

func (c cmd) runTaskList(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task list", run.Program+" team task list --team <id>", "List tasks for a team.")
	teamID := fs.String("team", "", "team id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task list does not accept positional arguments")
	}
	if *teamID == "" {
		return fmt.Errorf("team is required")
	}
	items, err := run.APIClient(globals).ListTeamTasks(ctx, *teamID)
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, items)
}

func (c cmd) runTaskCreateBatch(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task create-batch", run.Program+" team task create-batch --team <id> --created-by <participant> (--file <tasks.json> | --title <title>)", "Create tasks from a JSON file or direct single-task flags.")
	teamID := fs.String("team", "", "team id")
	createdBy := fs.String("created-by", "", "creator participant id")
	executionChannel := fs.String("execution-channel", teampkg.DefaultExecutionChannel, "execution channel: csgclaw or feishu")
	filePath := fs.String("file", "", "path to tasks JSON file")
	idRef := fs.String("id-ref", "", "single task id_ref")
	title := fs.String("title", "", "single task title")
	body := fs.String("body", "", "single task body")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task create-batch does not accept positional arguments")
	}
	if *teamID == "" {
		return fmt.Errorf("team is required")
	}
	if *createdBy == "" {
		return fmt.Errorf("created_by is required")
	}
	var req apitypes.CreateTeamTasksBatchRequest
	if *filePath != "" {
		if *idRef != "" || *title != "" || *body != "" {
			return fmt.Errorf("file cannot be combined with id-ref, title, or body")
		}
		data, err := os.ReadFile(*filePath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return fmt.Errorf("decode batch file: %w", err)
		}
	} else {
		if *title == "" {
			return fmt.Errorf("file or title is required")
		}
		req.Tasks = []apitypes.CreateTeamBatchTaskRequest{{
			IDRef: *idRef,
			Title: *title,
			Body:  *body,
		}}
	}
	req.CreatedBy = *createdBy
	req.ExecutionChannel = *executionChannel
	resp, err := run.APIClient(globals).CreateTeamTasksBatch(ctx, *teamID, req)
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, resp.Tasks)
}

func (c cmd) runTaskPlan(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task plan", run.Program+" team task plan --team <id> --task <id> [--start]", "Plan child tasks for a parent task.")
	teamID := fs.String("team", "", "team id")
	taskID := fs.String("task", "", "parent task id")
	autoStart := fs.Bool("start", false, "start the parent task after planning")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task plan does not accept positional arguments")
	}
	if *teamID == "" || *taskID == "" {
		return fmt.Errorf("team and task are required")
	}
	resp, err := run.APIClient(globals).PlanTeamTask(ctx, *teamID, *taskID, "", *autoStart)
	if err != nil {
		return err
	}
	tasks := make([]apitypes.TeamTask, 0, 1+len(resp.CreatedTasks))
	tasks = append(tasks, resp.Task)
	tasks = append(tasks, resp.CreatedTasks...)
	return command.RenderTeamTasks(globals.Output, run.Stdout, tasks)
}

func (c cmd) runTaskStart(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task start", run.Program+" team task start --team <id> --task <id>", "Start a parent task and dispatch ready subtasks.")
	teamID := fs.String("team", "", "team id")
	taskID := fs.String("task", "", "parent task id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task start does not accept positional arguments")
	}
	if *teamID == "" || *taskID == "" {
		return fmt.Errorf("team and task are required")
	}
	resp, err := run.APIClient(globals).StartTeamTask(ctx, *teamID, *taskID, "")
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, []apitypes.TeamTask{resp.Task})
}

func (c cmd) runTaskClaim(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task claim", run.Program+" team task claim --team <id> --task <id> --participant-id <participant>", "Claim a specific task.")
	teamID := fs.String("team", "", "team id")
	taskID := fs.String("task", "", "task id")
	participantID := fs.String("participant-id", "", "worker participant id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task claim does not accept positional arguments")
	}
	if *teamID == "" || *taskID == "" || *participantID == "" {
		return fmt.Errorf("team, task, and participant_id are required")
	}
	item, err := run.APIClient(globals).ClaimTeamTask(ctx, *teamID, *taskID, *participantID)
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, []apitypes.TeamTask{item})
}

func (c cmd) runTaskClaimNext(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task claim-next", run.Program+" team task claim-next [flags]", "Claim the next available task.")
	teamID := fs.String("team", "", "team id")
	participantID := fs.String("participant-id", "", "worker participant id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task claim-next does not accept positional arguments")
	}
	if *participantID == "" {
		return fmt.Errorf("participant_id is required")
	}
	item, err := run.APIClient(globals).ClaimNextTeamTask(ctx, apitypes.ClaimNextTeamTaskRequest{
		TeamID:        *teamID,
		ParticipantID: *participantID,
	})
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, []apitypes.TeamTask{item})
}

func (c cmd) runTaskAssign(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task assign", run.Program+" team task assign --team <id> --task <id> --participant-id <participant> --actor-id <actor>", "Assign a team task to a worker.")
	teamID := fs.String("team", "", "team id")
	taskID := fs.String("task", "", "task id")
	participantID := fs.String("participant-id", "", "worker participant id")
	actorID := fs.String("actor-id", "", "actor id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task assign does not accept positional arguments")
	}
	if *teamID == "" || *taskID == "" || *participantID == "" || *actorID == "" {
		return fmt.Errorf("team, task, participant_id, and actor_id are required")
	}
	item, err := run.APIClient(globals).AssignTeamTask(ctx, *teamID, *taskID, *actorID, *participantID)
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, []apitypes.TeamTask{item})
}

func (c cmd) runTaskUpdate(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("team task update", run.Program+" team task update --team <id> --task <id> --actor-id <participant> --status <status>", "Update a team task status.")
	teamID := fs.String("team", "", "team id")
	taskID := fs.String("task", "", "task id")
	actorID := fs.String("actor-id", "", "actor participant id")
	status := fs.String("status", "", "new status: blocked, completed, or failed")
	result := fs.String("result", "", "task result text")
	errorText := fs.String("error", "", "task error text")
	reason := fs.String("reason", "", "blocking reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("team task update does not accept positional arguments")
	}
	if *teamID == "" || *taskID == "" || *actorID == "" || *status == "" {
		return fmt.Errorf("team, task, actor_id, and status are required")
	}
	item, err := run.APIClient(globals).UpdateTeamTask(ctx, *teamID, *taskID, *actorID, apitypes.PatchTeamTaskRequest{
		Status: *status,
		Result: *result,
		Error:  *errorText,
		Reason: *reason,
	})
	if err != nil {
		return err
	}
	return command.RenderTeamTasks(globals.Output, run.Stdout, []apitypes.TeamTask{item})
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
