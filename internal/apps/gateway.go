package apps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A catalog revision is a numeric cache key. Use a random initial
// generation across launches and keep updates ordered within the process.
var catalogRevision atomic.Uint64

func init() {
	var seed [8]byte
	rand.Read(seed[:])
	catalogRevision.Store(binary.LittleEndian.Uint64(seed[:]) >> 1)
}

type platformTool struct {
	tool    *mcp.Tool
	handler mcp.ToolHandler
}

func (s *Service) isReadOnly(agentID string) bool {
	return s.options.ReadOnly != nil && s.options.ReadOnly(agentID)
}
func toolReadOnly(tool *mcp.Tool) bool {
	return tool != nil && tool.Annotations != nil && tool.Annotations.ReadOnlyHint
}

func (s *Service) gatewayLocked(agentID string) *gateway {
	if g := s.gateways[agentID]; g != nil {
		return g
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "csgclaw", Version: "1.0.0"}, &mcp.ServerOptions{Logger: quietLogger})
	// The SDK serializes individual mutations. Also serialize tools/list
	// across an entire replacement, including on existing MCP sessions.
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				s.mu.Lock()
				defer s.mu.Unlock()
			}
			return next(ctx, method, req)
		}
	})
	g := &gateway{server: server, revision: catalogRevision.Add(1), readOnly: s.isReadOnly(agentID), platformTools: map[string]platformTool{}}
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{JSONResponse: true, SessionTimeout: 30 * time.Minute, Logger: quietLogger})
	g.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.refreshReadOnly(agentID); transport.ServeHTTP(w, r) })
	s.gateways[agentID] = g
	return g
}

// Handler is called only after the API has authorized the request for agentID.
// The SDK handler owns a separate session map for each Agent, preventing a
// session initialized under one path from being reused under another Agent.
func (s *Service) Handler(agentID string) http.Handler {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gatewayLocked(agentID).handler
}
func (s *Service) Revision(agentID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gatewayLocked(agentID).revision
}

func (s *Service) RegisterTool(agentID string, tool *mcp.Tool, handler mcp.ToolHandler) {
	s.mu.Lock()
	g := s.gatewayLocked(agentID)
	s.registerToolLocked(g, agentID, tool, handler)
	g.revision = catalogRevision.Add(1)
	s.mu.Unlock()
}

func (s *Service) registerToolLocked(g *gateway, agentID string, tool *mcp.Tool, handler mcp.ToolHandler) {
	wrapped := func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if s.isReadOnly(agentID) && !toolReadOnly(tool) {
			return nil, fmt.Errorf("Agent is read-only")
		}
		return handler(ctx, request)
	}
	g.platformTools[tool.Name] = platformTool{tool: tool, handler: wrapped}
	if !g.readOnly || toolReadOnly(tool) {
		g.server.AddTool(tool, wrapped)
	}
}

func (s *Service) refreshReadOnly(agentID string) {
	s.mu.Lock()
	readOnly := s.isReadOnly(agentID)
	g := s.gatewayLocked(agentID)
	if g.readOnly == readOnly {
		s.mu.Unlock()
		return
	}
	g.readOnly = readOnly
	for name, platform := range g.platformTools {
		g.server.RemoveTools(name)
		if !readOnly || toolReadOnly(platform.tool) {
			g.server.AddTool(platform.tool, platform.handler)
		}
	}
	s.refreshAppsLocked(agentID, g)
	revision := g.revision
	s.mu.Unlock()
	// A profile change may be observed during the runtime's own MCP reload.
	// Do not make that initialization wait on another reload request.
	go s.notify(agentID, revision)
}

// Reattach under the same revision as the platform permission change.
func (s *Service) refreshAppsLocked(agentID string, g *gateway) {
	for _, e := range s.entries {
		if e.record.AgentID == agentID && e.connection != nil {
			g.server.RemoveTools(e.connection.toolNames...)
			e.connection.toolNames = nil
			if e.record.active() && !e.record.Disconnected {
				s.attachToolsLocked(e, g)
			}
		}
	}
	g.revision = catalogRevision.Add(1)
}

func (s *Service) notify(agentID string, revision uint64) {
	if revision != 0 && s.options.OnCatalogChanged != nil {
		s.options.OnCatalogChanged(agentID, revision)
	}
}

func toolName(id, name string) string {
	slug := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, name)
	if len(slug) > 10 {
		slug = slug[:10]
	}
	hash := sha256.Sum256([]byte(id + "\x00" + name))
	return "app_" + id + "_" + slug + "_" + hex.EncodeToString(hash[:8])
}

func (s *Service) detachLocked(e *entry) uint64 {
	s.stopRecoveryLocked(e)
	return s.detachConnectionLocked(e)
}

func (s *Service) detachConnectionLocked(e *entry) uint64 {
	if e.pendingCancel != nil {
		e.pendingCancel()
		e.pendingCancel = nil
	}
	conn := e.connection
	e.connection = nil
	if conn == nil || len(conn.toolNames) == 0 {
		return 0
	}
	g := s.gatewayLocked(e.record.AgentID)
	g.server.RemoveTools(conn.toolNames...)
	g.revision = catalogRevision.Add(1)
	return g.revision
}

func (s *Service) attachLocked(e *entry) uint64 {
	conn := e.connection
	if conn == nil {
		return 0
	}
	g := s.gatewayLocked(e.record.AgentID)
	s.attachToolsLocked(e, g)
	g.revision = catalogRevision.Add(1)
	return g.revision
}

func (s *Service) attachToolsLocked(e *entry, g *gateway) {
	conn := e.connection
	conn.toolNames = nil
	if useGitLabToolSearch(e.record.AppID, conn.tools) {
		if !g.readOnly || slices.ContainsFunc(conn.tools, toolReadOnly) {
			s.attachGitLabToolsLocked(e, g)
		}
		return
	}
	for _, upstream := range conn.tools {
		if g.readOnly && !toolReadOnly(upstream) {
			continue
		}
		tool := *upstream
		tool.Name = toolName(e.record.InstallationID, upstream.Name)
		tool.Description = strings.TrimSpace(upstream.Description + fmt.Sprintf("\n\nApp instance: %q; service: %s; installation ID: %s.", e.record.Name, e.record.AppID, e.record.InstallationID))
		if conn.tokens != nil {
			tool.Description += " Uses Feishu application identity (tenant_access_token); user identity and user OAuth are unavailable in this mode."
		}
		id, agentID, name, generation := e.record.InstallationID, e.record.AgentID, upstream.Name, e.generation
		g.server.AddTool(&tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return s.call(ctx, agentID, id, generation, name, req)
		})
		conn.toolNames = append(conn.toolNames, tool.Name)
	}
}

func (s *Service) call(ctx context.Context, agentID, id string, generation uint64, name string, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	readOnly := s.isReadOnly(agentID)
	s.mu.Lock()
	e, err := s.findLocked(agentID, id)
	if err != nil || e.generation != generation || !e.record.active() || e.record.Disconnected || e.connection == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("App is no longer connected or enabled")
	}
	conn := e.connection
	index := slices.IndexFunc(conn.tools, func(tool *mcp.Tool) bool { return tool.Name == name })
	if index < 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("Unknown App tool")
	}
	if readOnly && !toolReadOnly(conn.tools[index]) {
		s.mu.Unlock()
		return nil, fmt.Errorf("Agent is read-only")
	}
	config := e.record.Config
	s.mu.Unlock()
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(config.ToolTimeoutSec)*time.Second)
	defer cancel()
	params := req.Params
	result, err := callAppTool(callCtx, conn, &mcp.CallToolParams{Meta: params.Meta, Name: name, Arguments: params.Arguments, InputResponses: params.InputResponses, RequestState: params.RequestState})
	if conn.tokens != nil && (feishuTokenRejected(result) || feishuRPCTokenRejected(err)) {
		s.failConnectionDetail(agentID, id, conn, connectionError("app_feishu_token_rejected", "Feishu rejected the refreshed application token. Check application credentials and reconnect.", 0, true))
	}
	if err != nil {
		if errors.Is(err, mcp.ErrSessionMissing) {
			s.failConnectionDetail(agentID, id, conn, connectionError("app_mcp_connection_closed", "MCP session expired", 0, false))
			return nil, fmt.Errorf("MCP session expired")
		}
		var detail *ConnectionError
		if errors.As(err, &detail) {
			s.failConnectionDetail(agentID, id, conn, detail)
			return nil, detail
		}
		if errors.Is(err, errAuthentication) {
			s.failConnection(agentID, id, conn, "authorization_required", "App authorization is no longer valid; reconnect the App")
			return nil, errAuthentication
		}
		var rpcErr *jsonrpc.Error
		if errors.As(err, &rpcErr) {
			return nil, &jsonrpc.Error{Code: rpcErr.Code, Message: "Upstream App rejected the tool call"}
		}
		if detail := conn.httpAuth.latestFailure(); detail != nil {
			s.failConnectionDetail(agentID, id, conn, detail)
			return nil, detail
		}
		if ctx.Err() == nil && callCtx.Err() == nil {
			s.failConnection(agentID, id, conn, "error", "MCP connection failed; reconnect the App")
		}
		return nil, fmt.Errorf("App tool call failed; verify the service connection and permissions")
	}
	return result, nil
}

func (s *Service) failConnectionDetail(agentID, id string, conn *connection, err error) {
	item := Installation{}
	setConnectionError(&item, err)
	s.failConnection(agentID, id, conn, item.Status, item.LastError, err)
}

func (s *Service) failConnection(agentID, id string, conn *connection, status, message string, cause ...error) {
	s.mu.Lock()
	e, err := s.findLocked(agentID, id)
	if err != nil || e.connection != conn {
		s.mu.Unlock()
		return
	}
	revision := s.detachLocked(e)
	e.generation++
	e.record.Status = status
	e.record.LastError = message
	e.record.LastErrorCode = ""
	e.record.LastErrorHTTPStatus = 0
	if len(cause) > 0 {
		setConnectionError(&e.record.Installation, cause[0])
	}
	e.record.UpdatedAt = time.Now().UTC()
	_ = s.persistLocked(id, &e.record)
	s.startRecoveryLocked(e)
	s.mu.Unlock()
	conn.close()
	s.notify(agentID, revision)
}

func (s *Service) watch(agentID, id string, conn *connection) {
	waitErr := conn.session.Wait()
	s.mu.Lock()
	e, err := s.findLocked(agentID, id)
	if err != nil || e.connection != conn || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	revision := s.detachLocked(e)
	e.generation++
	e.record.Status = "error"
	e.record.LastError = "MCP connection closed"
	e.record.LastErrorCode = "app_mcp_connection_closed"
	e.record.LastErrorHTTPStatus = 0
	e.record.UpdatedAt = time.Now().UTC()
	var detail *ConnectionError
	if errors.Is(waitErr, mcp.ErrSessionMissing) {
		detail = connectionError("app_mcp_connection_closed", "MCP session expired", 0, false)
	} else if !errors.As(waitErr, &detail) {
		detail = conn.httpAuth.latestFailure()
	}
	if detail != nil {
		setConnectionError(&e.record.Installation, detail)
	}
	logMCPConnectionFailure("session_closed", agentID, e.record.AppID, e.record.Config, e.record.Credentials, waitErr, detail)
	_ = s.persistLocked(id, &e.record)
	s.startRecoveryLocked(e)
	s.mu.Unlock()
	conn.close()
	s.notify(agentID, revision)
}

func (s *Service) refreshTools(agentID, id string, generation uint64) {
	s.mu.Lock()
	e, err := s.findLocked(agentID, id)
	if err != nil || e.generation != generation || e.connection == nil {
		s.mu.Unlock()
		return
	}
	conn := e.connection
	timeout := e.record.Config.ToolTimeoutSec
	s.mu.Unlock()
	select {
	case conn.refreshMu <- struct{}{}:
		defer func() { <-conn.refreshMu }()
	default:
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	tools, err := listTools(ctx, conn.session)
	s.mu.Lock()
	e, found := s.findLocked(agentID, id)
	if found != nil || e.generation != generation || e.connection != conn {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.mu.Unlock()
		var detail *ConnectionError
		if errors.Is(err, mcp.ErrSessionMissing) {
			detail = connectionError("app_mcp_connection_closed", "MCP session expired", 0, false)
		} else if !errors.As(err, &detail) {
			detail = conn.httpAuth.latestFailure()
		}
		if detail != nil {
			s.failConnectionDetail(agentID, id, conn, detail)
		} else {
			s.failConnection(agentID, id, conn, "error", "MCP tool discovery failed")
		}
		return
	}
	g := s.gatewayLocked(agentID)
	g.server.RemoveTools(conn.toolNames...)
	conn.tools = tools
	conn.toolNames = nil
	var revision uint64
	if e.record.active() && !e.record.Disconnected {
		revision = s.attachLocked(e)
	}
	s.mu.Unlock()
	s.notify(agentID, revision)
}

// PlatformRegistration pairs an immutable definition with its validated handler.
type PlatformRegistration struct {
	Tool    *mcp.Tool
	Handler mcp.ToolHandler
}

// ReplacePlatformTools publishes a complete generation. Run the returned
// notification after releasing the caller's registration lock.
func (s *Service) ReplacePlatformTools(agentID string, registrations []PlatformRegistration) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.gatewayLocked(agentID)
	readOnly := s.isReadOnly(agentID)
	if readOnly != g.readOnly {
		g.readOnly = readOnly
		s.refreshAppsLocked(agentID, g)
	} else {
		g.revision = catalogRevision.Add(1)
	}
	previous := g.platformTools
	g.platformTools = make(map[string]platformTool, len(registrations))
	for _, r := range registrations {
		s.registerToolLocked(g, agentID, r.Tool, r.Handler)
	}
	for name := range previous {
		current, ok := g.platformTools[name]
		if !ok || readOnly && !toolReadOnly(current.tool) {
			g.server.RemoveTools(name)
		}
	}
	revision := g.revision
	return func() { s.notify(agentID, revision) }
}

// InstalledToolNames uses active installation registrations, never name prefixes.
func (s *Service) InstalledToolNames(agentID string) map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := map[string]bool{}
	for _, e := range s.entries {
		if e.record.AgentID == agentID && e.connection != nil {
			for _, name := range e.connection.toolNames {
				names[name] = true
			}
		}
	}
	return names
}

// PlatformTools snapshots the current authorized platform catalog. Registered
// definitions are immutable. Never reuse a snapshot for a later discovery.
func (s *Service) PlatformTools(agentID string) map[string]*mcp.Tool {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.gatewayLocked(agentID)
	readOnly := s.isReadOnly(agentID)
	result := make(map[string]*mcp.Tool, len(g.platformTools))
	for name, p := range g.platformTools {
		if !readOnly || toolReadOnly(p.tool) {
			result[name] = p.tool
		}
	}
	return result
}
