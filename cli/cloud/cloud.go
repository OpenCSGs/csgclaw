package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"

	"csgclaw/cli/command"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apiclient"
	"csgclaw/internal/participant"
	"csgclaw/internal/relay"
)

type cmd struct{}

func NewCmd() command.Command { return cmd{} }
func (cmd) Name() string      { return "cloud" }
func (cmd) Summary() string   { return "Discover and manage cloud agents." }

func (c cmd) Run(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	if len(args) == 0 || command.IsHelpArg(args[0]) {
		run.UsageCommandGroup(c, run.Program+" cloud <subcommand> [flags]", []string{
			"list [--scope public|mine|added|all]   List cloud agents",
			"get --id ID --connection-id ID       Inspect a cloud agent",
			"profile --id ID --connection-id ID  Read the running cloud agent's profile and instructions",
			"resources --id ID --connection-id ID --type TYPE  List cloud skills, connectors, or knowledge bases",
			"recall --id ID --connection-id ID    Add the cloud agent to My Agents (alias: add)",
			"remove --id ID --connection-id ID    Remove from My Agents",
			"template --id ID --connection-id ID  Check whether the source template is accessible",
			"clone --id ID --connection-id ID --name NAME   Create locally from its source template",
			"publication --agent ID              Check a local agent's Relay publication status",
			"publish --agent ID                  Publish a local agent to the public Relay directory",
			"unpublish --agent ID                Withdraw a local agent's Relay publication after confirmation",
		})
		return flag.ErrHelp
	}
	action := args[0]
	switch action {
	case "publication", "publish", "unpublish":
		return c.runPublication(ctx, run, action, args[1:], globals)
	case "profile", "resources":
		return c.runCloudRead(ctx, run, action, args[1:], globals)
	}
	fs := run.NewFlagSet("cloud "+action, run.Program+" cloud "+action+" [flags]", c.Summary())
	id := fs.String("id", "", "cloud agent ID")
	connection := fs.String("connection-id", "", "cloud connection ID from cloud list")
	scope := fs.String("scope", "all", "all, public, mine (owned), or added (My Agents)")
	name := fs.String("name", "", "new local agent name for clone")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("cloud %s does not accept positional arguments", action)
	}
	if action != "list" && (*id == "" || *connection == "") {
		return fmt.Errorf("cloud %s requires --id and --connection-id", action)
	}

	client := run.APIClient(globals)
	catalog := "/api/v1/relay/agents"
	favorites := "/api/v1/relay/favorites"
	connectionQuery := "?" + (url.Values{"connection_id": {*connection}}).Encode()
	switch action {
	case "list", "get":
		var result struct {
			Data []relay.CatalogEntry `json:"data"`
		}
		if action == "get" {
			catalog = catalog + connectionQuery + "&agent_id=" + url.QueryEscape(*id)
		}
		if err := client.GetJSON(ctx, catalog, &result); err != nil {
			return err
		}
		if action == "get" && len(result.Data) == 0 {
			return fmt.Errorf("cloud agent was not found")
		}
		var added map[[2]string]bool
		switch *scope {
		case "all", "public", "mine":
		case "added":
			var result struct {
				Items []struct {
					AgentID      string `json:"agent_id"`
					ConnectionID string `json:"connection_id"`
					Added        bool   `json:"added"`
				} `json:"items"`
			}
			if err := client.GetJSON(ctx, favorites, &result); err != nil {
				return err
			}
			added = make(map[[2]string]bool)
			for _, item := range result.Items {
				added[[2]string{item.AgentID, item.ConnectionID}] = item.Added
			}
		default:
			return fmt.Errorf("invalid cloud scope %q", *scope)
		}
		items := make([]relay.CatalogEntry, 0, len(result.Data))
		for _, item := range result.Data {
			if *scope == "all" || (*scope == "public" && item.Agent.Visibility == "public") ||
				(*scope == "mine" && item.OwnedByCurrentUser) ||
				(*scope == "added" && added[[2]string{item.Agent.ID, item.ConnectionID}]) {
				items = append(items, item)
			}
		}
		return command.WriteJSON(run.Stdout, items)
	case "recall", "add", "remove":
		body := map[string]any{"agent_id": *id, "connection_id": *connection, "added": action != "remove"}
		var result json.RawMessage
		if err := client.DoJSON(ctx, http.MethodPut, favorites, body, &result); err != nil {
			return err
		}
		return command.WriteJSON(run.Stdout, result)
	case "template", "clone":
		if action == "clone" && *name == "" {
			return fmt.Errorf("cloud clone requires --name")
		}
		var result struct {
			Data *relay.TemplateProfile `json:"data"`
		}
		if err := client.GetJSON(ctx, catalog+"/"+url.PathEscape(*id)+"/template"+connectionQuery, &result); err != nil {
			return err
		}
		templateID := ""
		if result.Data != nil {
			templateID = result.Data.RepoPath
		}
		if templateID == "" {
			var entries struct {
				Data []relay.CatalogEntry `json:"data"`
			}
			if err := client.GetJSON(ctx, catalog+connectionQuery+"&agent_id="+url.QueryEscape(*id), &entries); err != nil {
				return err
			}
			if len(entries.Data) == 1 {
				templateID = entries.Data[0].TemplateRepoPath
			}
		}
		if templateID != "" {
			if _, err := client.GetHubTemplate(ctx, templateID); err != nil {
				var apiErr *apiclient.APIError
				if !errors.As(err, &apiErr) || (apiErr.Status != http.StatusForbidden && apiErr.Status != http.StatusNotFound) {
					return err
				}
				templateID = ""
			}
		}
		if action == "template" {
			return command.WriteJSON(run.Stdout, struct {
				Available bool   `json:"available"`
				RepoPath  string `json:"repo_path,omitempty"`
			}{Available: templateID != "", RepoPath: templateID})
		}
		if templateID == "" {
			return fmt.Errorf("cloud agent has no accessible source template")
		}
		spec := &agent.CreateAgentSpec{Name: *name, FromTemplate: templateID, Role: agent.RoleWorker}
		created, err := client.CreateParticipant(ctx, participant.CreateRequest{
			Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, Name: *name,
			AgentBinding: participant.AgentBindingSpec{Mode: participant.BindingModeCreate, Agent: spec},
		})
		if err != nil {
			return err
		}
		return command.RenderParticipants(globals.Output, run.Stdout, []participant.Participant{created})
	default:
		return fmt.Errorf("unknown cloud subcommand %q", action)
	}
}
