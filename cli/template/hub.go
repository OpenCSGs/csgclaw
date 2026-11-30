package template

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"

	"csgclaw/cli/command"
	"csgclaw/internal/apiclient"
	"csgclaw/internal/apitypes"
)

type cmd struct{}

func NewCmd() command.Command {
	return cmd{}
}

func (cmd) Name() string {
	return "template"
}

func (cmd) Summary() string {
	return "Discover agent templates."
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
	case "get":
		return c.runGet(ctx, run, args[1:], globals)
	case "publish", "save":
		return c.runPublish(ctx, run, args[0], args[1:], globals)
	case "delete":
		return c.runDelete(ctx, run, args[1:], globals)
	default:
		c.usage(run)
		return fmt.Errorf("unknown template subcommand %q", args[0])
	}
}

func (c cmd) usage(run *command.Context) {
	run.UsageCommandGroup(c, run.Program+" template <subcommand> [flags]", []string{
		"list               List templates",
		"get <template>     Show one template",
		"publish            Publish an existing agent or local template to the community",
		"save               Save an agent as a local template",
		"delete --id ID     Delete a local template after confirmation",
	})
}

func (c cmd) runList(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("template list", run.Program+" template list [flags]", "List templates.")
	scope := fs.String("scope", "", "local, remote, or empty for all")
	owned := fs.Bool("official-and-owned", false, "show the official and owned remote templates")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("template list does not accept positional arguments")
	}

	if *scope != "" && *scope != "local" && *scope != "remote" {
		return fmt.Errorf("invalid template scope")
	}
	if *owned && *scope == "local" {
		return fmt.Errorf("--official-and-owned requires remote scope")
	}
	query := url.Values{}
	if *scope != "" {
		query.Set("scope", *scope)
	}
	if *owned {
		query.Set("scope", "remote")
		query.Set("group", "official-and-owned")
	}
	var items []apitypes.HubTemplate
	path := "/api/v1/hub/templates"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := run.APIClient(globals).GetJSON(ctx, path, &items)
	if err != nil {
		return err
	}
	return renderTemplates(globals.Output, run.Stdout, items)
}

func (c cmd) runGet(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("template get", run.Program+" template get <template> [flags]", "Show a template.")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) != 1 {
		return fmt.Errorf("template get requires exactly one template id")
	}

	item, err := getTemplate(ctx, run.APIClient(globals), rest[0])
	if err != nil {
		return err
	}
	return renderTemplate(globals.Output, run.Stdout, item)
}

func (c cmd) runPublish(ctx context.Context, run *command.Context, action string, args []string, globals command.GlobalOptions) error {
	defaultRegistry := "official"
	if action == "save" {
		defaultRegistry = "local"
	}
	fs := run.NewFlagSet("template "+action, run.Program+" template "+action+" --agent ID | --template ID [flags]", "Save or publish an agent template.")
	agentID := fs.String("agent", "", "existing agent id to publish")
	templateID := fs.String("template", "", "existing local template ID to publish")
	displayName := fs.String("display-name", "", "template display name")
	registry := fs.String("registry", defaultRegistry, "template registry to publish into")
	name := fs.String("name", "", "template name (starts with a letter; up to 32 letters, numbers, underscores, or hyphens)")
	description := fs.String("description", "", "template description")
	commitMessage := fs.String("message", "", "optional template version commit message")
	includeMemory := fs.Bool("include-memory", false, "include agent memory (may contain private conversation-derived information)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) != 0 {
		return fmt.Errorf("template publish does not accept positional arguments")
	}
	if (*agentID == "") == (*templateID == "") || (action == "save" && (*templateID != "" || *registry != "local")) {
		return fmt.Errorf("specify --agent to save or publish an agent, or --template to publish an existing local template")
	}

	request := apitypes.CreateHubTemplateRequest{
		AgentID:          *agentID,
		TemplateID:       *templateID,
		CommitMessage:    *commitMessage,
		Registry:         *registry,
		Name:             *name,
		IncludeMemory:    *includeMemory,
		RequireExactName: strings.TrimSpace(*name) != "",
	}
	if *includeMemory {
		fmt.Fprintln(run.Stderr, "Warning: agent memory may contain private information derived from conversation history.")
	}
	fs.Visit(func(flag *flag.Flag) {
		switch flag.Name {
		case "description":
			request.Description = description
		case "display-name":
			request.DisplayName = displayName
		}
	})
	item, err := publishTemplate(ctx, run.APIClient(globals), request)
	if err != nil {
		return err
	}
	return renderTemplate(globals.Output, run.Stdout, item)
}

func getTemplate(ctx context.Context, client *apiclient.Client, id string) (apitypes.HubTemplate, error) {
	var item apitypes.HubTemplate
	encodedID := url.PathEscape(url.PathEscape(strings.TrimSpace(id)))
	if err := client.GetJSON(ctx, "/api/v1/hub/templates/"+encodedID, &item); err != nil {
		return apitypes.HubTemplate{}, err
	}
	return item, nil
}

func publishTemplate(ctx context.Context, client *apiclient.Client, req apitypes.CreateHubTemplateRequest) (apitypes.HubTemplate, error) {
	var item apitypes.HubTemplate
	if err := client.DoJSON(ctx, "POST", "/api/v1/hub/templates", req, &item); err != nil {
		return apitypes.HubTemplate{}, err
	}
	return item, nil
}

func renderTemplates(output string, w io.Writer, items []apitypes.HubTemplate) error {
	switch output {
	case "", "table":
		return renderTemplatesTable(w, items)
	case "json":
		return command.WriteJSON(w, items)
	default:
		return fmt.Errorf("unsupported output format %q", output)
	}
}

func renderTemplate(output string, w io.Writer, item apitypes.HubTemplate) error {
	switch output {
	case "", "table":
		return renderTemplatesTable(w, []apitypes.HubTemplate{item})
	case "json":
		return command.WriteJSON(w, item)
	default:
		return fmt.Errorf("unsupported output format %q", output)
	}
}

func renderTemplatesTable(w io.Writer, items []apitypes.HubTemplate) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tREGISTRY\tKIND\tRUNTIME\tIMAGE")
	for _, item := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			displayField(item.ID),
			displayField(item.Name),
			displayField(item.Source.Name),
			displayField(item.Source.Kind),
			displayField(item.RuntimeKind),
			displayField(item.Image),
		)
	}
	return tw.Flush()
}

func displayField(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	return value
}

func (c cmd) runDelete(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("template delete", run.Program+" template delete --id ID [flags]", "Delete a local template.")
	id := fs.String("id", "", "local template ID")
	confirmation := command.AddDeletionConfirmation(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	*id = strings.TrimSpace(*id)
	if !strings.HasPrefix(*id, "local.") || fs.NArg() != 0 {
		return fmt.Errorf("template delete requires a local template ID")
	}
	client := run.APIClient(globals)
	if confirmation.Requested() {
		item, err := getTemplate(ctx, client, *id)
		if err != nil {
			return err
		}
		return confirmation.Request(run.Stdout, "template", *id, item.Name)
	}
	path := "/api/v1/hub/templates/" + url.PathEscape(*id)
	if err := confirmation.Delete(ctx, client, path, *id); err != nil {
		return err
	}
	return command.RenderAction(globals.Output, run.Stdout, command.ActionResult{Command: "template", Action: "delete", Status: "deleted", ID: *id, Message: "Local template deleted."})
}
