package cloud

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"csgclaw/cli/command"
	"csgclaw/internal/relay"
)

func (c cmd) runCloudRead(ctx context.Context, run *command.Context, action string, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("cloud "+action, run.Program+" cloud "+action+" --id ID --connection-id ID [flags]", c.Summary())
	id := fs.String("id", "", "cloud agent ID")
	connectionID := fs.String("connection-id", "", "cloud connection ID from cloud list")
	var resourceType, search, cursor *string
	var limit *int
	if action == "resources" {
		resourceType = fs.String("type", "", "resource type: skill, connector, or knowledge_base")
		search = fs.String("search", "", "filter by resource name")
		cursor = fs.String("cursor", "", "next_cursor from the previous page")
		limit = fs.Int("limit", 20, "resources per page (1–100)")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || strings.TrimSpace(*id) == "" || strings.TrimSpace(*connectionID) == "" {
		return fmt.Errorf("cloud %s requires --id and --connection-id and takes no positional arguments", action)
	}
	path := "/api/v1/relay/agents/" + url.PathEscape(*id) + "/" + action
	query := url.Values{"connection_id": {*connectionID}}
	client := run.APIClient(globals)
	if action == "profile" {
		var profile relay.CloudProfile
		if err := client.GetJSON(ctx, path+"?"+query.Encode(), &profile); err != nil {
			return err
		}
		return command.WriteJSON(run.Stdout, profile)
	}
	switch *resourceType {
	case "skill", "connector", "knowledge_base":
	default:
		return fmt.Errorf("cloud resources requires --type skill, connector, or knowledge_base")
	}
	if *limit < 1 || *limit > 100 {
		return fmt.Errorf("cloud resources --limit must be between 1 and 100")
	}
	query.Set("type", *resourceType)
	query.Set("pagination", "cursor")
	query.Set("limit", strconv.Itoa(*limit))
	if *search != "" {
		query.Set("search", *search)
	}
	if *cursor != "" {
		query.Set("cursor", *cursor)
	}
	var page relay.ResourcePage
	if err := client.GetJSON(ctx, path+"?"+query.Encode(), &page); err != nil {
		return err
	}
	return command.WriteJSON(run.Stdout, page)
}

func (c cmd) runPublication(ctx context.Context, run *command.Context, action string, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("cloud "+action, run.Program+" cloud "+action+" --agent ID [flags]", c.Summary())
	id := fs.String("agent", "", "local agent ID from agent list")
	var confirmation command.DeletionConfirmation
	if action == "unpublish" {
		confirmation = command.AddDeletionConfirmation(fs)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || strings.TrimSpace(*id) == "" {
		return fmt.Errorf("cloud %s requires --agent and takes no positional arguments", action)
	}
	client := run.APIClient(globals)
	path := "/api/v1/agents/" + url.PathEscape(*id) + "/relay"
	var status relay.PublicationStatus
	var err error
	switch action {
	case "publication":
		err = client.GetJSON(ctx, path, &status)
	case "publish":
		err = client.DoJSON(ctx, http.MethodPost, path, struct{}{}, &status)
	case "unpublish":
		if confirmation.Requested() {
			item, err := client.GetAgent(ctx, *id)
			if err != nil {
				return err
			}
			return confirmation.Request(run.Stdout, "publication", *id, item.Name)
		}
		err = confirmation.DeleteJSON(ctx, client, path, *id, &status)
	}
	if err != nil {
		return err
	}
	return command.WriteJSON(run.Stdout, status)
}
