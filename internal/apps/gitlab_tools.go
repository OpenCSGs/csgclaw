package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	gitLabSearchTool = "search_gitlab_tools"
	gitLabCallTool   = "call_gitlab_tool"
)

func useGitLabToolSearch(appID string, tools []*mcp.Tool) bool {
	if appID != "gitlab" {
		return false
	}
	if len(tools) > 30 {
		return true
	}
	data, err := json.Marshal(tools)
	return err == nil && len(data) > 32*1024
}

func gitLabGatewayTools(id, instance string, readOnly bool) [2]*mcp.Tool {
	return [2]*mcp.Tool{
		{
			Name:        toolName(id, gitLabSearchTool),
			Description: fmt.Sprintf("Find operations in GitLab instance %q by keyword. Pass an exact operation name in name to retrieve its argument schema before calling it.", instance),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"name":{"type":"string"}},"additionalProperties":false}`),
		},
		{
			Name:        toolName(id, gitLabCallTool),
			Description: fmt.Sprintf("Call a discovered operation in GitLab instance %q using its exact name and argument object. Use the GitLab search tool to retrieve its schema first.", instance),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
			InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1},"arguments":{"type":"object"}},"required":["name","arguments"],"additionalProperties":false}`),
		},
	}
}

func (s *Service) attachGitLabToolsLocked(e *entry, g *gateway) {
	id, agentID, generation := e.record.InstallationID, e.record.AgentID, e.generation
	tools := gitLabGatewayTools(id, e.record.Name, g.readOnly)
	g.server.AddTool(tools[0], func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return s.searchGitLabTools(agentID, id, generation, req.Params.Arguments)
	})
	g.server.AddTool(tools[1], func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input struct {
			Name      string                     `json:"name"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &input); err != nil || input.Name == "" || input.Arguments == nil {
			return nil, fmt.Errorf("invalid GitLab call arguments")
		}
		arguments, err := json.Marshal(input.Arguments)
		if err != nil {
			return nil, fmt.Errorf("invalid GitLab call arguments")
		}
		params := *req.Params
		params.Arguments = arguments
		return s.call(ctx, agentID, id, generation, input.Name, &mcp.CallToolRequest{Params: &params})
	})
	e.connection.toolNames = []string{tools[0].Name, tools[1].Name}
}

func (s *Service) searchGitLabTools(agentID, id string, generation uint64, arguments json.RawMessage) (*mcp.CallToolResult, error) {
	var input struct {
		Query string `json:"query"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return nil, fmt.Errorf("invalid GitLab search arguments")
	}
	keywords := strings.Fields(strings.ToLower(input.Query))
	if len(keywords) == 0 && input.Name == "" {
		return nil, fmt.Errorf("provide a search query or exact GitLab operation name")
	}

	readOnly := s.isReadOnly(agentID)
	s.mu.Lock()
	e, err := s.findLocked(agentID, id)
	if err != nil || e.generation != generation || !e.record.active() || e.record.Disconnected || e.connection == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("App is no longer connected or enabled")
	}
	tools := e.connection.tools
	s.mu.Unlock()

	type match struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		InputSchema any    `json:"inputSchema,omitempty"`
	}
	matches := make([]match, 0, 8)
	for _, tool := range tools {
		if readOnly && !toolReadOnly(tool) {
			continue
		}
		if input.Name != "" {
			if tool.Name == input.Name {
				matches = append(matches, match{tool.Name, tool.Description, tool.InputSchema})
				break
			}
			continue
		}
		description := tool.Description
		searchable := strings.ToLower(tool.Name + " " + description)
		if !containsGitLabKeywords(searchable, keywords) {
			continue
		}
		if len(description) > 240 {
			end := 240
			for !utf8.RuneStart(description[end]) {
				end--
			}
			description = description[:end] + "…"
		}
		matches = append(matches, match{Name: tool.Name, Description: description})
		if len(matches) == cap(matches) {
			break
		}
	}
	data, err := json.Marshal(matches)
	if err != nil {
		return nil, fmt.Errorf("cannot encode GitLab tool schema")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
}

func containsGitLabKeywords(text string, keywords []string) bool {
	for _, keyword := range keywords {
		if !strings.Contains(text, keyword) {
			return false
		}
	}
	return true
}
