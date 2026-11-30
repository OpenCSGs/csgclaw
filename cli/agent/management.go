package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"csgclaw/cli/command"
	"csgclaw/internal/apitypes"
)

func (c cmd) runManagement(ctx context.Context, run *command.Context, group string, args []string, globals command.GlobalOptions) error {
	action := group
	switch group {
	case "instructions", "skill", "mcp", "knowledge":
		if len(args) == 0 || command.IsHelpArg(args[0]) {
			if group == "instructions" {
				fmt.Fprintf(run.Stderr, "Usage: %s agent instructions <get|set> --id ID [--text TEXT]\n", run.Program)
			} else {
				fmt.Fprintf(run.Stderr, "Usage: %s agent %s <list|available|add|remove|enable|disable> [flags]\n", run.Program, group)
			}
			return fmt.Errorf("specify a subcommand for %s", group)
		}
		action, args = args[0], args[1:]
	}
	fs := run.NewFlagSet("agent "+group, run.Program+" agent "+group+" [flags]", "Manage agent settings and resources.")
	id := fs.String("id", "", "agent ID")
	var name, search, text string
	var textSpecified bool
	switch group {
	case "instructions":
		if action == "set" {
			fs.Func("text", "custom agent instructions; an empty value clears them", func(value string) error {
				text, textSpecified = value, true
				return nil
			})
		}
	case "skill", "mcp", "knowledge":
		if action != "list" && action != "available" {
			fs.StringVar(&name, "name", "", "resource name or remote knowledge base ID")
		}
		if group == "knowledge" && action == "available" {
			fs.StringVar(&search, "search", "", "search available remote knowledge bases")
		}
	}
	patch := map[string]any{}
	profile := map[string]any{}
	if group == "update" {
		for _, field := range []struct{ flag, key string }{{"name", "name"}, {"description", "description"}, {"runtime", "runtime_kind"}, {"instructions", "instructions"}} {
			fs.Func(field.flag, "set "+field.flag, func(value string) error { patch[field.key] = value; return nil })
		}
		for _, field := range []struct{ flag, key string }{{"model-id", "model_id"}, {"provider-id", "provider_id"}, {"env-json", "env"}} {
			fs.Func(field.flag, "set "+field.flag, func(value string) error {
				if field.key != "env" {
					profile[field.key] = value
					return nil
				}
				var values map[string]*string
				if err := json.Unmarshal([]byte(value), &values); err != nil || values == nil {
					return fmt.Errorf("environment must be a JSON object of string values (or null to remove an entry)")
				}
				profile[field.key] = values
				return nil
			})
		}
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if strings.TrimSpace(*id) == "" && action != "available" {
		return fmt.Errorf("agent %s requires --id", group)
	}
	client := run.APIClient(globals)
	target := "/api/v1/agents/" + url.PathEscape(*id)
	method, path := http.MethodGet, target
	var body any
	switch group {
	case "get":
	case "archive-impact":
		path += "/archive-impact"
	case "update":
		if len(profile) > 0 {
			patch["model_config_patch"] = profile
		}
		if len(patch) == 0 {
			return fmt.Errorf("specify at least one agent field to update")
		}
		method, body = http.MethodPatch, patch
	case "instructions":
		path += "/instructions"
		if action == "set" {
			if !textSpecified {
				return fmt.Errorf("agent instructions set requires --text")
			}
			if err := client.DoJSON(ctx, http.MethodPatch, target, map[string]string{"instructions": text}, nil); err != nil {
				return err
			}
		} else if action != "get" {
			return fmt.Errorf("unknown instructions subcommand %q", action)
		}
	default:
		if action != "list" && action != "available" && strings.TrimSpace(name) == "" {
			return fmt.Errorf("agent %s %s requires --name", group, action)
		}
		switch action {
		case "list":
			switch group {
			case "skill":
				path += "/skill-summaries"
			case "mcp":
				path += "/mcp-servers?summary=true&kind=mcp"
			case "knowledge":
				path += "/mcp-servers?summary=true&kind=knowledge"
			}
		case "available":
			switch group {
			case "skill":
				path = "/api/v1/skills"
			case "mcp":
				path = "/api/v1/mcp-servers?summary=true"
			case "knowledge":
				path = "/api/v1/knowledge-bases/remote?" + (url.Values{"search": {search}}).Encode()
			}
		case "add":
			method = http.MethodPost
			switch group {
			case "skill":
				path += "/skills:batchAdd"
				body = map[string]any{"names": []string{name}}
			case "mcp":
				path += "/mcp-servers:batchAdd"
				body = map[string]any{"names": []string{name}}
			case "knowledge":
				id, err := strconv.ParseInt(name, 10, 64)
				if err != nil || id < 1 {
					return fmt.Errorf("knowledge base ID must be a positive integer")
				}
				path += "/mcp-servers:batchAdd"
				body = map[string]any{"knowledge_base_ids": []int64{id}}
			}
		case "remove":
			if group == "skill" {
				method = http.MethodDelete
				path += "/skills/" + url.PathEscape(name)
			} else {
				method = http.MethodPost
				path += "/mcp-servers:batchDelete"
				body = map[string]any{"names": []string{name}}
			}
		case "enable", "disable":
			listPath, resourcePath := "/mcp-servers", "/mcp-servers/"
			if group == "skill" {
				listPath, resourcePath = "/skill-summaries", "/skills/"
			}
			version, err := client.GetResourceVersion(ctx, target+listPath+"?pagination=page&page=1&per=1")
			if err != nil {
				return err
			}
			method = http.MethodPut
			path += resourcePath + url.PathEscape(name) + "/enabled"
			body = map[string]any{"enabled": action == "enable", "resource_version": version}
		default:
			return fmt.Errorf("unknown agent %s subcommand %q", group, action)
		}
	}
	if group == "get" || group == "update" {
		var result apitypes.Agent
		if err := client.DoJSON(ctx, method, path, body, &result); err != nil {
			return err
		}
		return command.RenderAgents(globals.Output, run.Stdout, []apitypes.Agent{result})
	}
	if group == "skill" && (action == "add" || action == "remove") {
		if err := client.DoJSON(ctx, method, path, body, nil); err != nil {
			return err
		}
		return command.RenderAction(globals.Output, run.Stdout, command.ActionResult{Command: "agent skill", Action: action, ID: name, Status: "ok"})
	}
	var result json.RawMessage
	if err := client.DoJSON(ctx, method, path, body, &result); err != nil {
		return err
	}
	return command.WriteJSON(run.Stdout, result)
}
