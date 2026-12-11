package apps

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestGitLabGatewayDiscoversToolsOnDemand(t *testing.T) {
	ctx := t.Context()
	var readOnly atomic.Bool
	var calls atomic.Int32
	upstream := mcp.NewServer(&mcp.Implementation{Name: "gitlab", Version: "1"}, nil)
	for i := range 31 {
		mcpName := fmt.Sprintf("issue_%02d", i)
		upstream.AddTool(&mcp.Tool{
			Name: mcpName, Description: "GitLab issue operation",
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: i == 0},
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"issue_id": map[string]any{"type": "integer"}}},
		}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}}, nil
		})
	}
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, nil))
	t.Cleanup(server.Close)

	s := newTestService(t, Options{ReadOnly: func(string) bool { return readOnly.Load() }})
	app := addHTTP(t, s, "agent", "gitlab", "Work", server.URL, "fixture")
	client := gatewayClient(t, s, "agent")
	list, err := client.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 2 {
		t.Fatalf("gateway tools = %v, err = %v", list, err)
	}
	callable, err := s.CallableTools(ctx, "agent", app.InstallationID)
	if err != nil || len(callable) != 2 {
		t.Fatalf("callable tools = %v, err = %v", callable, err)
	}
	invoke := func(tool string, args map[string]any) (*mcp.CallToolResult, error) {
		return client.CallTool(ctx, &mcp.CallToolParams{Name: toolName(app.InstallationID, tool), Arguments: args})
	}
	summary, err := invoke(gitLabSearchTool, map[string]any{"query": "issue"})
	if err != nil || !strings.Contains(summary.Content[0].(*mcp.TextContent).Text, "issue_00") ||
		strings.Contains(summary.Content[0].(*mcp.TextContent).Text, "inputSchema") {
		t.Fatalf("search result = %v, err = %v", summary, err)
	}
	detail, err := invoke(gitLabSearchTool, map[string]any{"name": "issue_00"})
	if err != nil || !strings.Contains(detail.Content[0].(*mcp.TextContent).Text, "issue_id") {
		t.Fatalf("schema result = %v, err = %v", detail, err)
	}
	readOnly.Store(true)
	args := map[string]any{"name": "issue_01", "arguments": map[string]any{"issue_id": 42}}
	if _, err := invoke(gitLabCallTool, args); err == nil {
		t.Fatal("read-only Agent called a write operation")
	}
	args["name"] = "missing"
	if _, err := invoke(gitLabCallTool, args); err == nil {
		t.Fatal("Agent called an operation absent from the catalog")
	}
	args["name"] = "issue_00"
	result, err := invoke(gitLabCallTool, args)
	if err != nil || result.Content[0].(*mcp.TextContent).Text != `{"issue_id":42}` || calls.Load() != 1 {
		t.Fatalf("result = %v, err = %v, upstream calls = %d", result, err, calls.Load())
	}
}

func TestGitLabRestoreSharesStatelessCatalogByCredential(t *testing.T) {
	var discoveries atomic.Int32
	upstream := mcp.NewServer(&mcp.Implementation{Name: "gitlab", Version: "1"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	upstream.AddTool(&mcp.Tool{Name: "issue_list", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	upstream.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				discoveries.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	t.Cleanup(server.Close)

	s := newTestService(t, Options{})
	for i, token := range []string{"same", "same", "different"} {
		addHTTP(t, s, fmt.Sprintf("agent-%d", i), "gitlab", fmt.Sprintf("GitLab-%d", i), server.URL, token)
	}
	discoveries.Store(0)
	if err := s.RestoreAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := discoveries.Load(); count != 2 {
		t.Fatalf("tools/list requests = %d, want 2 for two credential sets", count)
	}
}

func TestGitLabQuickProbeSkipsUpstreamToolList(t *testing.T) {
	var discoveries atomic.Int32
	upstream := mcp.NewServer(&mcp.Implementation{Name: "gitlab", Version: "1"}, nil)
	upstream.AddTool(&mcp.Tool{Name: "issue_list", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	})
	upstream.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				discoveries.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, nil))
	t.Cleanup(server.Close)
	s := newTestService(t, Options{})
	request := ProbeRequest{AppID: "gitlab", Config: Config{URL: server.URL, AuthMode: "none"}, SkipToolDiscovery: true}

	result, err := s.Probe(t.Context(), "", request)
	if err != nil || !result.Connected || !result.ToolsUnchecked || result.ServerInfo == nil || len(result.Tools) != 0 || discoveries.Load() != 0 {
		t.Fatalf("quick probe = %+v, err = %v, tools/list calls = %d", result, err, discoveries.Load())
	}

	request.SkipToolDiscovery = false
	result, err = s.Probe(t.Context(), "", request)
	if err != nil || !result.Connected || result.ToolsUnchecked || len(result.Tools) != 1 || discoveries.Load() != 1 {
		t.Fatalf("full probe = %+v, err = %v, tools/list calls = %d", result, err, discoveries.Load())
	}
}
