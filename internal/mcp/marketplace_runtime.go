package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"csgclaw/internal/mcpschema"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const MarketplaceRuntimeProxyPath = "/api/v1/opencsg-marketplace-mcp/"

// The proxy key is independent of the management credential, which can use a public default.
var marketplaceRuntimeProxyKey = []byte(rand.Text())

// MarketplaceRuntimeProxyURL points to an Agent's bound Marketplace MCP.
func MarketplaceRuntimeProxyURL(baseURL, agentID, name string) string {
	return strings.TrimRight(baseURL, "/") + MarketplaceRuntimeProxyPath + url.PathEscape(agentID) + "/" + url.PathEscape(name)
}

// MarketplaceRuntimeProxyToken grants access to one MCP binding on one Agent.
func MarketplaceRuntimeProxyToken(agentID, name string) string {
	if agentID == "" || name == "" {
		return ""
	}
	mac := hmac.New(sha256.New, marketplaceRuntimeProxyKey)
	mac.Write([]byte(MarketplaceRuntimeProxyURL("", agentID, name)))
	return hex.EncodeToString(mac.Sum(nil))
}

// ValidMarketplaceRuntimeProxyToken verifies the scoped credential.
func ValidMarketplaceRuntimeProxyToken(agentID, name, token string) bool {
	expected := MarketplaceRuntimeProxyToken(agentID, name)
	return expected != "" && hmac.Equal([]byte(token), []byte(expected))
}

// NeedsMarketplaceRuntimeProxy reports which enabled bindings use the local
// Streamable HTTP proxy for login or legacy SSE transport.
func NeedsMarketplaceRuntimeProxy(binding map[string]any) bool {
	if !mcpschema.ServerEnabled(binding) {
		return false
	}
	if UsesMarketplaceLogin(binding) {
		return true
	}
	meta, _ := binding[ManagedMetaKey].(map[string]any)
	entry, _ := meta[ManagedMetaNamespace].(map[string]any)
	return entry["type"] == RemoteHubMCPType && stringField(entry, "auth_type") == "" &&
		IsRemoteHubServer(binding) && remoteServerTransport(stringField(binding, "transport")) == "sse" &&
		stringField(binding, "command") == "" && validateProbeEndpoint(stringField(binding, "url")) == nil
}

// PrepareMarketplaceRuntimeConnection prepares the upstream connection without
// modifying the persisted Agent binding.
func PrepareMarketplaceRuntimeConnection(binding map[string]any) (map[string]any, error) {
	if !NeedsMarketplaceRuntimeProxy(binding) {
		return nil, ErrServerNotFound
	}
	transport := remoteServerTransport(stringField(binding, "transport"))
	if transport == "" || stringField(binding, "command") != "" {
		return nil, ErrInvalidServerConfig
	}
	config := cloneMap(binding)
	config["transport"] = transport
	if UsesMarketplaceLogin(binding) {
		token, err := marketplaceLoginToken(stringField(binding, "url"))
		if err != nil {
			return nil, err
		}
		setProbeBearerToken(config, token)
	}
	return config, nil
}

// NewMarketplaceRuntimeServer creates a downstream MCP server for one client
// session. It retains the upstream session across tool discovery and calls.
func NewMarketplaceRuntimeServer(name string, loadConnection func() (map[string]any, error)) *mcpsdk.Server {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: name, Version: "1.0.0"}, nil)
	upstream := &marketplaceUpstream{
		onToolsChanged: func() {
			// The SDK emits list-change notifications through catalog mutations.
			// This marker never appears in tools/list, which is forwarded upstream.
			const marker = "csgclaw_marketplace_list_change"
			server.AddTool(&mcpsdk.Tool{Name: marker, InputSchema: map[string]any{"type": "object"}}, nil)
			server.RemoveTools(marker)
		},
	}
	server.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			switch method {
			case "initialize", "server/discover", "tools/list", "tools/call",
				"resources/list", "resources/templates/list", "resources/read",
				"prompts/list", "prompts/get", "completion/complete":
			default:
				return next(ctx, method, req)
			}
			config, err := loadConnection()
			if err != nil {
				return nil, errors.New("marketplace MCP connection is unavailable")
			}
			var call *mcpsdk.CallToolParamsRaw
			var state string
			var responses mcpsdk.InputResponseMap
			switch request := req.(type) {
			case *mcpsdk.GetPromptRequest:
				if request.Params != nil {
					state, responses = request.Params.RequestState, request.Params.InputResponses
				}
			case *mcpsdk.ReadResourceRequest:
				if request.Params != nil {
					state, responses = request.Params.RequestState, request.Params.InputResponses
				}
			}
			if req, ok := req.(*mcpsdk.CallToolRequest); ok {
				call = req.Params
				if call == nil {
					return nil, errors.New("missing marketplace MCP tool parameters")
				}
				state, responses = call.RequestState, call.InputResponses
			}
			var session *mcpsdk.ClientSession
			if method == "server/discover" {
				var closeSession func()
				session, closeSession, err = connectMarketplaceUpstream(ctx, name, config, nil, nil)
				if err == nil {
					defer func() { go closeSession() }()
				}
			} else {
				session, err = upstream.connect(ctx, req.GetSession().(*mcpsdk.ServerSession), name, config, state != "" || len(responses) != 0)
			}
			if err != nil {
				return nil, err
			}
			toolCtx, cancel := context.WithTimeout(ctx, probeTimeout(config, "tool_timeout_sec", defaultProbeToolTimeout))
			defer cancel()
			if method == "initialize" || method == "server/discover" {
				result, err := next(ctx, method, req)
				if err != nil {
					return nil, err
				}
				info := session.InitializeResult()
				capabilities := marketplaceCapabilities(info.Capabilities)
				switch result := result.(type) {
				case *mcpsdk.InitializeResult:
					result.Capabilities, result.Instructions, result.ServerInfo = capabilities, info.Instructions, info.ServerInfo
				case *mcpsdk.DiscoverResult:
					result.Capabilities, result.Instructions = capabilities, info.Instructions
				}
				return result, nil
			}
			if method == "tools/list" {
				upstream.toolsListed.Store(true)
			}
			result, err := forwardMarketplaceRequest(toolCtx, session, req, call)
			if err != nil {
				return nil, errors.New("marketplace MCP request failed: " + method)
			}
			return result, nil
		}
	})
	return server
}

// Advertise the upstream features implemented by the bridge.
func marketplaceCapabilities(upstream *mcpsdk.ServerCapabilities) *mcpsdk.ServerCapabilities {
	caps := &mcpsdk.ServerCapabilities{}
	if upstream == nil {
		return caps
	}
	if upstream.Tools != nil {
		caps.Tools = &mcpsdk.ToolCapabilities{ListChanged: upstream.Tools.ListChanged}
	}
	if upstream.Resources != nil {
		caps.Resources = &mcpsdk.ResourceCapabilities{}
	}
	if upstream.Prompts != nil {
		caps.Prompts = &mcpsdk.PromptCapabilities{}
	}
	caps.Completions = upstream.Completions
	return caps
}

func forwardMarketplaceRequest(ctx context.Context, session *mcpsdk.ClientSession, req mcpsdk.Request, call *mcpsdk.CallToolParamsRaw) (mcpsdk.Result, error) {
	if call != nil {
		var arguments any
		if len(call.Arguments) != 0 {
			arguments = call.Arguments
		}
		return session.CallTool(ctx, &mcpsdk.CallToolParams{
			Meta: marketplaceUpstreamMeta(call.Meta), Name: call.Name, Arguments: arguments,
			InputResponses: call.InputResponses, RequestState: call.RequestState,
		})
	}
	switch request := req.(type) {
	case *mcpsdk.ListToolsRequest:
		return session.ListTools(ctx, marketplaceParams(request.Params))
	case *mcpsdk.ListResourcesRequest:
		return session.ListResources(ctx, marketplaceParams(request.Params))
	case *mcpsdk.ListResourceTemplatesRequest:
		return session.ListResourceTemplates(ctx, marketplaceParams(request.Params))
	case *mcpsdk.ReadResourceRequest:
		return session.ReadResource(ctx, marketplaceParams(request.Params))
	case *mcpsdk.ListPromptsRequest:
		return session.ListPrompts(ctx, marketplaceParams(request.Params))
	case *mcpsdk.GetPromptRequest:
		return session.GetPrompt(ctx, marketplaceParams(request.Params))
	case *mcpsdk.CompleteRequest:
		return session.Complete(ctx, marketplaceParams(request.Params))
	default:
		return nil, errors.New("unsupported marketplace MCP request")
	}
}

func marketplaceParams[T any, P interface {
	*T
	mcpsdk.Params
}](params P) P {
	if params == nil {
		return nil
	}
	copy := *params
	out := P(&copy)
	out.SetMeta(marketplaceUpstreamMeta(params.GetMeta()))
	return out
}

func marketplaceUpstreamMeta(meta mcpsdk.Meta) mcpsdk.Meta {
	meta = maps.Clone(meta)
	// The SDK adds the upstream connection's independently negotiated values.
	delete(meta, mcpsdk.MetaKeyProtocolVersion)
	delete(meta, mcpsdk.MetaKeyClientInfo)
	delete(meta, mcpsdk.MetaKeyClientCapabilities)
	return meta
}

type marketplaceUpstream struct {
	mu             sync.Mutex
	config         map[string]any
	session        *mcpsdk.ClientSession
	done           <-chan struct{}
	close          func()
	watchingClose  bool
	onToolsChanged func()
	toolsListed    atomic.Bool
}

func (u *marketplaceUpstream) connect(ctx context.Context, downstream *mcpsdk.ServerSession, name string, config map[string]any, continuing bool) (*mcpsdk.ClientSession, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.session != nil && reflect.DeepEqual(u.config, config) {
		select {
		case <-u.done:
		default:
			return u.session, nil
		}
	}
	if continuing {
		return nil, errors.New("marketplace MCP connection changed; start the tool call again")
	}
	if u.close != nil {
		go u.close()
		u.close = nil
		u.session = nil
	}
	// The HTTP request can finish while the MCP session remains open.
	session, closeSession, err := connectMarketplaceUpstream(context.WithoutCancel(ctx), name, config, u.onToolsChanged, u.toolsListed.Load)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		_ = session.Wait()
		close(done)
		closeSession()
	}()
	u.config = config
	u.session = session
	u.done = done
	u.close = closeSession
	if !u.watchingClose {
		u.watchingClose = true
		go func() {
			_ = downstream.Wait()
			u.mu.Lock()
			closeUpstream := u.close
			u.mu.Unlock()
			if closeUpstream != nil {
				closeUpstream()
			}
		}()
	}
	return session, nil
}

func connectMarketplaceUpstream(ctx context.Context, name string, config map[string]any, onToolsChanged func(), toolsListed func() bool) (*mcpsdk.ClientSession, func(), error) {
	streamable := remoteServerTransport(stringField(config, "transport")) == "streamable-http"
	options := &mcpsdk.ClientOptions{MultiRoundTrip: &mcpsdk.MultiRoundTripOptions{Disabled: true}}
	if !streamable && onToolsChanged != nil {
		options.ToolListChangedHandler = func(context.Context, *mcpsdk.ToolListChangedRequest) {
			onToolsChanged()
		}
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "csgclaw-marketplace-proxy", Version: "1.0.0"}, options)
	if streamable && onToolsChanged != nil {
		client.AddSendingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
			return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
				result, err := next(ctx, method, req)
				if tools, ok := result.(*mcpsdk.ListToolsResult); ok && tools != nil {
					// The separate notification stream cannot invalidate this SDK cache.
					tools.TTLMs = 0
				}
				return result, err
			}
		})
	}
	session, closeSession, err := connectMCPClient(ctx, name, config, func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}, client)
	if err != nil {
		return nil, nil, errors.New("could not connect to marketplace MCP")
	}
	info := session.InitializeResult()
	if onToolsChanged != nil && streamable &&
		info.Capabilities != nil && info.Capabilities.Tools != nil && info.Capabilities.Tools.ListChanged {
		listenCtx, cancel := context.WithCancel(ctx)
		go listenMarketplaceToolChanges(listenCtx, config, session, toolsListed, onToolsChanged)
		return session, func() {
			cancel()
			closeSession()
		}, nil
	}
	return session, closeSession, nil
}
