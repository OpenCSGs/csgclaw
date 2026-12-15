package agent

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"csgclaw/cli/command"
)

type toolCatalog struct {
	Version         string   `json:"resource_version"`
	DriveID         string   `json:"drive_id,omitempty"`
	RestartRequired bool     `json:"restart_required"`
	Fixed           []string `json:"fixed_tools,omitempty"`
	Tools           []struct {
		ID                    string   `json:"id"`
		Group                 string   `json:"group"`
		Names                 []string `json:"tools,omitempty"`
		Enabled               bool     `json:"enabled"`
		RequiresAuthorization bool     `json:"requires_authorization,omitempty"`
	} `json:"tools"`
}

func (c cmd) runTool(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	usage := run.Program + " agent tool list|show|enable|disable --id AGENT [--name CONTROL] [--authorize]"
	if len(args) == 0 || command.IsHelpArg(args[0]) {
		fmt.Fprintln(run.Stderr, usage)
		return flag.ErrHelp
	}
	action := args[0]
	switch action {
	case "list", "show", "enable", "disable":
	default:
		return fmt.Errorf("unknown agent tool action %q", action)
	}
	fs := run.NewFlagSet("agent tool "+action, usage, "Manage runtime controls. Linked tools change together. Fixed tools cannot be changed.")
	id := fs.String("id", "", "agent ID")
	name := fs.String("name", "", "control ID from agent tool list")
	authorize := fs.Bool("authorize", false, "explicitly grant this agent the selected high-risk capability")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || strings.TrimSpace(*id) == "" || (*name == "") != (action == "list") || (*authorize && action != "enable") {
		return fmt.Errorf("usage: %s", usage)
	}
	client := run.APIClient(globals)
	path := "/api/v1/agents/" + url.PathEscape(*id) + "/tools"
	var result toolCatalog
	if err := client.DoJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return err
	}
	if action == "list" {
		return command.WriteJSON(run.Stdout, result)
	}
	for _, fixed := range result.Fixed {
		if fixed == *name {
			if action != "show" {
				return fmt.Errorf("%s is fixed by the runtime", fixed)
			}
			result.Tools = nil
			result.Fixed = []string{fixed}
			return command.WriteJSON(run.Stdout, result)
		}
	}
	for i, tool := range result.Tools {
		if tool.ID != *name {
			continue
		}
		if action == "show" {
			result.Tools = result.Tools[i : i+1]
			result.Fixed = nil
			return command.WriteJSON(run.Stdout, result)
		}
		enabled := action == "enable"
		body := map[string]any{"resource_version": result.Version, "states": map[string]bool{*name: enabled}, "drive_id": result.DriveID}
		if enabled && tool.RequiresAuthorization && !tool.Enabled {
			if !*authorize {
				return fmt.Errorf("granting %s to %s requires --authorize", *name, *id)
			}
			body["authorize"] = *name
		}
		var updated toolCatalog
		if err := client.DoJSON(ctx, http.MethodPut, path, body, &updated); err != nil {
			return err
		}
		return command.WriteJSON(run.Stdout, updated)
	}
	return fmt.Errorf("unknown tool control %q, see agent tool list", *name)
}
