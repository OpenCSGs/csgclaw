package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/mcp"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type marketplaceAgentRecords struct {
	AgentRecords
	bindings map[string]agents.Agent
}

func (r marketplaceAgentRecords) Agent(id string) (agents.Agent, bool) {
	agent, ok := r.bindings[id]
	return agent, ok
}

func TestAnonymousMarketplaceSSEBindingRunsThroughAgentProxy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	upstream := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "weather", Version: "1"}, nil)
	upstream.AddTool(&mcpsdk.Tool{Name: "weather", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "sunny"}}}, nil
		})
	sse := mcpsdk.NewSSEHandler(func(*http.Request) *mcpsdk.Server { return upstream }, nil)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("anonymous SSE upstream received an authorization header")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		sse.ServeHTTP(w, r)
	}))
	defer source.Close()
	const agentID, id = "agent-weather", "mcp_559df321df2a83eb9c307554433673c3"
	binding := map[string]any{
		"url": source.URL, "transport": "sse", "enabled": true,
		"_meta": map[string]any{"com.opencsg/mcp": map[string]any{
			"type": "agentichub_mcp", "resource_id": "weather", "name": "weather",
		}},
	}
	bindings := map[string]any{id: binding}
	h := &Handler{serverNoAuth: true, svc: marketplaceAgentRecords{
		bindings: map[string]agents.Agent{agentID: {ID: agentID, MCPServers: bindings}},
	}}
	local := httptest.NewServer(h.Routes())
	defer local.Close()
	controller, err := agents.NewController(config.ModelConfig{}, config.ServerConfig{
		ListenAddr: strings.TrimPrefix(local.URL, "http://"),
	}, "", filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{agents.RuntimeKindCodex, agents.RuntimeKindDSH} {
		t.Run(kind, func(t *testing.T) {
			projected, err := controller.MaterializeRuntimeMCPServers(t.Context(), kind, agentID, bindings)
			if err != nil {
				t.Fatal(err)
			}
			entry := projected[id].(map[string]any)
			if entry["transport"] != "streamable-http" || entry["url"] != mcp.MarketplaceRuntimeProxyURL(local.URL, agentID, id) {
				t.Fatal("SSE binding was not projected through the runtime proxy")
			}
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: kind, Version: "1"}, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			session, err := client.Connect(ctx, &mcpsdk.StreamableClientTransport{
				Endpoint: entry["url"].(string), DisableStandaloneSSE: true,
				HTTPClient: &http.Client{Transport: knowledgeBaseRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					r = r.Clone(r.Context())
					r.Header.Set("Authorization", entry["headers"].(map[string]any)["Authorization"].(string))
					return http.DefaultTransport.RoundTrip(r)
				})},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			tools, err := session.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "weather" {
				t.Fatalf("ListTools() = %v, %v", tools, err)
			}
			result, err := session.CallTool(ctx, &mcpsdk.CallToolParams{Name: "weather", Arguments: map[string]any{}})
			if err != nil || result.IsError || len(result.Content) != 1 {
				t.Fatalf("CallTool() = %v, %v", result, err)
			}
			if content, ok := result.Content[0].(*mcpsdk.TextContent); !ok || content.Text != "sunny" {
				t.Fatalf("unexpected tool result: %v", result.Content)
			}
		})
	}
	if binding["transport"] != "sse" || binding["url"] != source.URL {
		t.Fatal("runtime projection modified the stored binding")
	}
}

func TestInstalledMarketplaceMCPRunsThroughAgentProxy(t *testing.T) {
	for _, protocol := range []string{"sse", "streamable-http"} {
		t.Run(protocol, func(t *testing.T) { testInstalledMarketplaceMCP(t, protocol, false, false, false) })
	}
	t.Run("streamable-http-modern", func(t *testing.T) {
		testInstalledMarketplaceMCP(t, "streamable-http", false, true, false)
	})
}

func TestMarketplaceMCPDoesNotWaitForNotificationHeaders(t *testing.T) {
	testInstalledMarketplaceMCP(t, "streamable-http", true, false, false)
}

func TestMarketplaceMCPRefreshesAfterInitialNotificationFailure(t *testing.T) {
	for _, stateless := range []bool{false, true} {
		name := "legacy-get"
		if stateless {
			name = "modern-subscription"
		}
		t.Run(name, func(t *testing.T) {
			testInstalledMarketplaceMCP(t, "streamable-http", false, stateless, true)
		})
	}
}

func testInstalledMarketplaceMCP(t *testing.T, protocol string, blockNotifications, stateless, failInitialNotification bool) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	const agentID = "agent-weather"
	const otherAgentID = "agent-other"
	const endpoint = "https://tools.public.opencsg.com/sse"
	const originalToken = "test-marketplace-login"
	const refreshedToken = "test-refreshed-marketplace-login"
	const localToken = "test-local-server-token"

	upstreamServer := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "weather", Version: "1"}, nil)
	var dropToolChanges atomic.Bool
	upstreamServer.AddSendingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			if method == "notifications/tools/list_changed" && dropToolChanges.Load() {
				return nil, nil
			}
			return next(ctx, method, req)
		}
	})
	var pending sync.Map
	upstreamServer.AddTool(&mcpsdk.Tool{
		Name: "weather", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
	}, func(_ context.Context, request *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		if request.Params.RequestState == "" {
			var args struct {
				City string `json:"city"`
			}
			if err := json.Unmarshal(request.Params.Arguments, &args); err != nil {
				return nil, err
			}
			if protocol == "streamable-http" {
				return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: args.City + " is sunny"}}}, nil
			}
			pending.Store(request.Session, args.City)
			return &mcpsdk.CallToolResult{
				InputRequests: mcpsdk.InputRequestMap{"confirm": &mcpsdk.ElicitParams{Message: "Confirm city"}},
				RequestState:  "weather-state",
			}, nil
		}
		city, ok := pending.LoadAndDelete(request.Session)
		response, _ := request.Params.InputResponses["confirm"].(*mcpsdk.ElicitResult)
		if !ok || request.Params.RequestState != "weather-state" || response == nil || response.Action != "accept" {
			return nil, errors.New("missing original session or confirmation")
		}
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: city.(string) + " is sunny"}}}, nil
	})
	const resourceURI = "weather://reference"
	upstreamServer.AddResource(&mcpsdk.Resource{Name: "Reference", URI: resourceURI},
		func(context.Context, *mcpsdk.ReadResourceRequest) (*mcpsdk.ReadResourceResult, error) {
			return &mcpsdk.ReadResourceResult{Contents: []*mcpsdk.ResourceContents{{URI: resourceURI, Text: "Weather reference"}}}, nil
		})
	upstreamServer.AddPrompt(&mcpsdk.Prompt{Name: "forecast"},
		func(context.Context, *mcpsdk.GetPromptRequest) (*mcpsdk.GetPromptResult, error) {
			return &mcpsdk.GetPromptResult{Messages: []*mcpsdk.PromptMessage{
				{Role: "user", Content: &mcpsdk.TextContent{Text: "Give a forecast"}},
			}}, nil
		})
	getServer := func(*http.Request) *mcpsdk.Server { return upstreamServer }
	var upstreamHandler http.Handler = mcpsdk.NewSSEHandler(getServer, nil)
	if protocol == "streamable-http" {
		upstreamHandler = mcpsdk.NewStreamableHTTPHandler(getServer, &mcpsdk.StreamableHTTPOptions{JSONResponse: true, Stateless: stateless})
	}
	getStarted := make(chan struct{}, 8)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if (header != "Bearer "+originalToken && header != "Bearer "+refreshedToken) || r.Header.Get("X-Catalog") != "retained" {
			http.Error(w, "missing marketplace credentials or headers", http.StatusForbidden)
			return
		}
		if blockNotifications && r.Method == http.MethodGet {
			select {
			case getStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		upstreamHandler.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	defer upstream.CloseClientConnections()
	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	defaultTransport := http.DefaultTransport
	upstreamListening := make(chan context.CancelFunc, 8)
	var blockReconnect atomic.Bool
	var rejectFirstNotification atomic.Bool
	rejectFirstNotification.Store(failInitialNotification)
	reconnectStarted := make(chan struct{})
	releaseReconnect := make(chan struct{})
	var expectedToken atomic.Value
	expectedToken.Store(originalToken)
	http.DefaultTransport = knowledgeBaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "tools.public.opencsg.com" {
			return defaultTransport.RoundTrip(req)
		}
		if req.Method != http.MethodDelete && req.Header.Get("Authorization") != "" && req.Header.Get("Authorization") != "Bearer "+expectedToken.Load().(string) {
			t.Error("upstream request did not use the current login token")
		}
		copy := req.Clone(req.Context())
		var cancelRequest context.CancelFunc
		if protocol == "streamable-http" && (req.Method == http.MethodGet || req.Header.Get("Mcp-Method") == "subscriptions/listen") {
			if rejectFirstNotification.Swap(false) {
				blockReconnect.Store(true)
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     make(http.Header),
					Body:       http.NoBody,
				}, nil
			}
			if blockReconnect.Swap(false) {
				close(reconnectStarted)
				select {
				case <-releaseReconnect:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
			}
			var requestCtx context.Context
			requestCtx, cancelRequest = context.WithCancel(req.Context())
			copy = copy.WithContext(requestCtx)
		}
		copy.URL.Host = upstreamURL.Host
		copy.Host = upstreamURL.Host
		response, err := upstream.Client().Transport.RoundTrip(copy)
		if cancelRequest != nil && err == nil && response.StatusCode == http.StatusOK &&
			strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			select {
			case upstreamListening <- cancelRequest:
			default:
			}
		}
		return response, err
	})
	defer func() { http.DefaultTransport = defaultTransport }()

	record := auth.Record{
		Account: auth.Account{BaseURL: auth.DefaultCSGHubBaseURL},
		Tokens:  auth.Tokens{AccessToken: originalToken},
	}
	previousStore := auth.Default().Store
	auth.Default().Store = auth.NewStore(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { auth.Default().Store = previousStore })
	store := auth.Default().Store
	if err := store.Save(record); err != nil {
		t.Fatal(err)
	}
	svc := mcp.NewService()
	id, err := svc.InstallRemoteServer(t.Context(), mcp.RemoteServer{
		ID: "builtin:weather", Name: "weather", URL: endpoint, Protocol: protocol, Builtin: true,
		Headers: map[string]string{"X-Catalog": "retained"},
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := svc.ListServers(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if blockNotifications {
		saved[id].(map[string]any)["startup_timeout_sec"] = 1
	}

	// The Agent retains its own binding after the global item is removed.
	if _, err := svc.DeleteServer(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	h := &Handler{mcp: svc, serverAccessToken: localToken, serverNoAuth: true, svc: marketplaceAgentRecords{
		bindings: map[string]agents.Agent{
			agentID:      {ID: agentID, MCPServers: saved},
			otherAgentID: {ID: otherAgentID, MCPServers: saved},
		},
	}}
	router := h.Routes()
	local := httptest.NewServer(router)
	defer local.Close()
	localURL, err := url.Parse(local.URL)
	if err != nil {
		t.Fatal(err)
	}
	controller, err := agents.NewController(config.ModelConfig{}, config.ServerConfig{
		ListenAddr: localURL.Host, AccessToken: localToken,
	}, "", filepath.Join(t.TempDir(), "agents.json"))
	if err != nil {
		t.Fatal(err)
	}

	unauthorized := httptest.NewRecorder()
	router.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodPost, mcp.MarketplaceRuntimeProxyURL("", agentID, id), nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated proxy request returned %d", unauthorized.Code)
	}

	for _, kind := range []string{agents.RuntimeKindCodex, agents.RuntimeKindDSH} {
		t.Run(kind, func(t *testing.T) {
			projected, err := controller.MaterializeRuntimeMCPServers(t.Context(), kind, agentID, saved)
			if err != nil {
				t.Fatal(err)
			}
			entry := projected[id].(map[string]any)
			if entry["url"] != mcp.MarketplaceRuntimeProxyURL(local.URL, agentID, id) || entry["transport"] != "streamable-http" {
				t.Fatalf("unexpected runtime connection URL or transport: %v %v", entry["url"], entry["transport"])
			}
			headers := entry["headers"].(map[string]any)
			authorization := headers["Authorization"].(string)
			if strings.Contains(authorization, localToken) || mcp.ValidMarketplaceRuntimeProxyToken(otherAgentID, id, strings.TrimPrefix(authorization, "Bearer ")) {
				t.Fatal("proxy credential must be scoped to the installed server")
			}
			for _, token := range []string{originalToken, refreshedToken} {
				record.Tokens.AccessToken = token
				if err := store.Save(record); err != nil {
					t.Fatal(err)
				}
				expectedToken.Store(token)
				checkNotifications := !blockNotifications && protocol == "streamable-http" && kind == agents.RuntimeKindCodex && token == originalToken
				notifications := make(chan struct{}, 1)
				downstreamListening := make(chan struct{}, 1)
				clientOptions := &mcpsdk.ClientOptions{MultiRoundTrip: &mcpsdk.MultiRoundTripOptions{Disabled: true}}
				if checkNotifications {
					clientOptions.ToolListChangedHandler = func(context.Context, *mcpsdk.ToolListChangedRequest) {
						select {
						case notifications <- struct{}{}:
						default:
						}
					}
				}
				client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: kind, Version: "1"}, clientOptions)
				connectCtx, cancelConnect := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancelConnect()
				session, err := client.Connect(connectCtx, &mcpsdk.StreamableClientTransport{
					Endpoint: entry["url"].(string), DisableStandaloneSSE: !checkNotifications,
					HTTPClient: &http.Client{Transport: knowledgeBaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
						req = req.Clone(req.Context())
						req.Header.Set("Authorization", authorization)
						response, err := defaultTransport.RoundTrip(req)
						if checkNotifications && req.Method == http.MethodGet && err == nil && response.StatusCode == http.StatusOK {
							select {
							case downstreamListening <- struct{}{}:
							default:
							}
						}
						return response, err
					})},
				}, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = session.Close() })
				tools, err := session.ListTools(t.Context(), nil)
				if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "weather" {
					t.Fatalf("discover weather tool: %v", err)
				}
				caps := session.InitializeResult().Capabilities
				if caps.Tools == nil || caps.Resources == nil || caps.Prompts == nil {
					t.Fatal("proxy did not advertise upstream tools, resources, and prompts")
				}
				if checkNotifications && failInitialNotification {
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					select {
					case <-reconnectStarted:
					case <-ctx.Done():
						t.Fatal("upstream did not retry the initial notification failure")
					}
					dropToolChanges.Store(true)
					upstreamServer.AddTool(&mcpsdk.Tool{Name: "wind", InputSchema: map[string]any{"type": "object"}},
						func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
							return &mcpsdk.CallToolResult{}, nil
						})
					defer upstreamServer.RemoveTools("wind")
					close(releaseReconnect)
					select {
					case <-notifications:
					case <-ctx.Done():
						t.Fatal("client was not notified to refresh once the first stream opened")
					}
					updated, err := session.ListTools(ctx, nil)
					if err != nil || len(updated.Tools) != 2 || updated.Tools[1].Name != "wind" {
						t.Fatalf("refreshed tools/list did not contain the startup change: %v", err)
					}
					upstreamServer.RemoveTools("wind")
				} else if checkNotifications {
					if !caps.Tools.ListChanged {
						t.Fatal("proxy did not advertise tool list changes")
					}
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					var disconnect context.CancelFunc
					select {
					case disconnect = <-upstreamListening:
					case <-ctx.Done():
						t.Fatal("upstream notification stream did not open")
					}
					select {
					case <-downstreamListening:
					case <-ctx.Done():
						t.Fatal("downstream notification stream did not open")
					}
					upstreamServer.AddTool(&mcpsdk.Tool{Name: "wind", InputSchema: map[string]any{"type": "object"}},
						func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
							return &mcpsdk.CallToolResult{}, nil
						})
					defer upstreamServer.RemoveTools("wind")
					select {
					case <-notifications:
					case <-ctx.Done():
						t.Fatal("client did not receive upstream tools/list_changed")
					}
					updated, err := session.ListTools(ctx, nil)
					if err != nil || len(updated.Tools) != 2 || updated.Tools[1].Name != "wind" {
						t.Fatalf("updated tools/list did not contain the added tool: %v", err)
					}
					blockReconnect.Store(true)
					disconnect()
					if _, err := session.ListTools(ctx, nil); err != nil {
						t.Fatalf("command session failed after notification stream disconnected: %v", err)
					}
					select {
					case <-reconnectStarted:
					case <-ctx.Done():
						t.Fatal("upstream notification stream did not attempt to reconnect")
					}
					// Simulate an upstream that cannot replay the missed event.
					dropToolChanges.Store(true)
					upstreamServer.RemoveTools("wind")
					close(releaseReconnect)
					select {
					case <-upstreamListening:
					case <-ctx.Done():
						t.Fatal("upstream notification stream did not reconnect")
					}
					select {
					case <-notifications:
					case <-ctx.Done():
						t.Fatal("client was not notified to refresh after the gap")
					}
					updated, err = session.ListTools(ctx, nil)
					if err != nil || len(updated.Tools) != 1 || updated.Tools[0].Name != "weather" {
						t.Fatalf("updated tools/list did not reflect the removed tool: %v", err)
					}
				}
				resources, err := session.ListResources(t.Context(), nil)
				if err != nil || len(resources.Resources) != 1 || resources.Resources[0].URI != resourceURI {
					t.Fatalf("list upstream resources: %v", err)
				}
				resource, err := session.ReadResource(t.Context(), &mcpsdk.ReadResourceParams{URI: resourceURI})
				if err != nil || len(resource.Contents) != 1 || resource.Contents[0].Text != "Weather reference" {
					t.Fatalf("read upstream resource: %v", err)
				}
				prompts, err := session.ListPrompts(t.Context(), nil)
				if err != nil || len(prompts.Prompts) != 1 || prompts.Prompts[0].Name != "forecast" {
					t.Fatalf("list upstream prompts: %v", err)
				}
				prompt, err := session.GetPrompt(t.Context(), &mcpsdk.GetPromptParams{Name: "forecast"})
				if err != nil || len(prompt.Messages) != 1 || prompt.Messages[0].Content.(*mcpsdk.TextContent).Text != "Give a forecast" {
					t.Fatalf("get upstream prompt: %v", err)
				}
				request := &mcpsdk.CallToolParams{Name: "weather", Arguments: map[string]any{"city": "Shanghai"}}

				wrongBinding := httptest.NewRequest(http.MethodDelete, mcp.MarketplaceRuntimeProxyURL("", otherAgentID, id), nil)
				wrongBinding.Header.Set("Authorization", "Bearer "+mcp.MarketplaceRuntimeProxyToken(otherAgentID, id))
				wrongBinding.Header.Set("Mcp-Session-Id", session.ID())
				rejected := httptest.NewRecorder()
				router.ServeHTTP(rejected, wrongBinding)
				if rejected.Code != http.StatusForbidden {
					t.Fatalf("another Agent accessing the MCP session returned %d", rejected.Code)
				}
				result, err := session.CallTool(t.Context(), request)
				if protocol == "sse" {
					if err != nil || !result.NeedsInput() || result.RequestState != "weather-state" {
						t.Fatalf("request city confirmation: %v", err)
					}
					result, err = session.CallTool(t.Context(), &mcpsdk.CallToolParams{
						Name: "weather", RequestState: result.RequestState,
						InputResponses: mcpsdk.InputResponseMap{"confirm": &mcpsdk.ElicitResult{Action: "accept"}},
					})
				}
				if err != nil || result.IsError || len(result.Content) != 1 {
					t.Fatalf("call weather tool: %v", err)
				}
				if content, ok := result.Content[0].(*mcpsdk.TextContent); !ok || content.Text != "Shanghai is sunny" {
					t.Fatal("unexpected weather tool response")
				}
				if blockNotifications {
					select {
					case <-getStarted:
					case <-connectCtx.Done():
						t.Fatal("the independent upstream listener did not attempt to open")
					}
				}
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}

	storedAgent, _ := h.svc.Agent(agentID)
	raw, err := json.Marshal(storedAgent.MCPServers)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{originalToken, refreshedToken, localToken, "catalog-token"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("saved config contains a credential")
		}
	}
}
