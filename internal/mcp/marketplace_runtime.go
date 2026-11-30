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

	"csgclaw/internal/mcpschema"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const marketplaceRuntimeProxyPath = "/api/v1/opencsg-marketplace-mcp/"

// The proxy key is independent of the management credential, which can use a public default.
var marketplaceRuntimeProxyKey = []byte(rand.Text())

// MarketplaceRuntimeProxyURL points to an Agent's bound Marketplace MCP.
func MarketplaceRuntimeProxyURL(baseURL, agentID, name string) string {
	return strings.TrimRight(baseURL, "/") + marketplaceRuntimeProxyPath + url.PathEscape(agentID) + "/" + url.PathEscape(name)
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

// PrepareMarketplaceRuntimeConnection resolves the current login for an Agent
// binding without modifying its persisted data.
func PrepareMarketplaceRuntimeConnection(binding map[string]any) (map[string]any, error) {
	if !UsesMarketplaceLogin(binding) || !mcpschema.ServerEnabled(binding) {
		return nil, ErrServerNotFound
	}
	transport := remoteServerTransport(stringField(binding, "transport"))
	if transport == "" || stringField(binding, "command") != "" {
		return nil, ErrInvalidServerConfig
	}
	token, err := marketplaceLoginToken(stringField(binding, "url"))
	if err != nil {
		return nil, err
	}
	config := cloneMap(binding)
	config["transport"] = transport
	setProbeBearerToken(config, token)
	return config, nil
}

// NewMarketplaceRuntimeServer creates a downstream MCP server for one client
// session. It retains the upstream session across tool discovery and calls.
func NewMarketplaceRuntimeServer(name string, loadConnection func() (map[string]any, error)) *mcpsdk.Server {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: name, Version: "1.0.0"}, &mcpsdk.ServerOptions{
		Capabilities: &mcpsdk.ServerCapabilities{Tools: &mcpsdk.ToolCapabilities{}},
	})
	upstream := &marketplaceUpstream{}
	server.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			switch method {
			case "tools/list", "tools/call":
			default:
				return next(ctx, method, req)
			}
			config, err := loadConnection()
			if err != nil {
				return nil, errors.New("marketplace MCP connection is unavailable")
			}
			var call *mcpsdk.CallToolParamsRaw
			if req, ok := req.(*mcpsdk.CallToolRequest); ok {
				call = req.Params
				if call == nil {
					return nil, errors.New("missing marketplace MCP tool parameters")
				}
			}
			continuing := call != nil && (call.RequestState != "" || len(call.InputResponses) != 0)
			session, err := upstream.connect(ctx, req.GetSession().(*mcpsdk.ServerSession), name, config, continuing)
			if err != nil {
				return nil, err
			}
			toolCtx, cancel := context.WithTimeout(ctx, probeTimeout(config, "tool_timeout_sec", defaultProbeToolTimeout))
			defer cancel()
			if call == nil {
				params := req.(*mcpsdk.ListToolsRequest).Params
				if params != nil {
					copy := *params
					copy.Meta = marketplaceUpstreamMeta(params.Meta)
					params = &copy
				}
				result, err := session.ListTools(toolCtx, params)
				if err != nil {
					return nil, errors.New("could not list marketplace MCP tools")
				}
				return result, nil
			}
			var arguments any
			if len(call.Arguments) != 0 {
				arguments = call.Arguments
			}
			result, err := session.CallTool(toolCtx, &mcpsdk.CallToolParams{
				Meta: marketplaceUpstreamMeta(call.Meta), Name: call.Name, Arguments: arguments,
				InputResponses: call.InputResponses, RequestState: call.RequestState,
			})
			if err != nil {
				return nil, errors.New("could not call marketplace MCP tool")
			}
			return result, nil
		}
	})
	return server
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
	mu            sync.Mutex
	config        map[string]any
	session       *mcpsdk.ClientSession
	done          <-chan struct{}
	close         func()
	watchingClose bool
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
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "csgclaw-marketplace-proxy", Version: "1.0.0"}, &mcpsdk.ClientOptions{
		MultiRoundTrip: &mcpsdk.MultiRoundTripOptions{Disabled: true},
	})
	session, closeSession, err := connectMCPClient(context.WithoutCancel(ctx), name, config, func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}, client)
	if err != nil {
		return nil, errors.New("could not connect to marketplace MCP")
	}
	done := make(chan struct{})
	go func() {
		_ = session.Wait()
		close(done)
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
