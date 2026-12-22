package codex

import (
	"context"
	"crypto/rand"
	"csgclaw/internal/agentengine/contract"
	"encoding/json"
	"fmt"
	"strings"
)

// ActiveTurnContext validates a caller's already-bound native thread and turn.
// It never guesses the latest conversation or creates/restores a runtime.
func (r *Runtime) ActiveTurnContext(runtimeID, threadID, turnID string) (context.Context, error) {
	if strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" {
		return nil, fmt.Errorf("thread ID and turn ID are required")
	}
	manager, ok := r.currentSessionManager().(*appServerManager)
	if !ok {
		return nil, fmt.Errorf("runtime is not active")
	}
	manager.mu.RLock()
	live := manager.sessions[strings.TrimSpace(runtimeID)]
	manager.mu.RUnlock()
	return live.activeTurnContext(threadID, turnID)
}

func (live *liveSession) activeTurnContext(threadID, turnID string) (context.Context, error) {
	if live == nil || !live.appServerPublishesFilesForThread(threadID) {
		return nil, fmt.Errorf("thread is not available for file delivery")
	}
	ctx, ok := live.appServerTurnContext(threadID, turnID)
	if !ok || ctx.Err() != nil {
		return nil, fmt.Errorf("thread and turn are not active")
	}
	return ctx, nil
}

// AgentTurnContext resolves the exact native thread and turn carried in Codex
// MCP metadata. The returned conversation is the persisted Engine binding.
func (r *Runtime) AgentTurnContext(agentID, threadID, turnID string) (context.Context, string, error) {
	_, live, err := r.activeAgentSession(agentID)
	if err != nil {
		return nil, "", err
	}
	return live.agentTurnContext(threadID, turnID)
}

func (live *liveSession) agentTurnContext(threadID, turnID string) (context.Context, string, error) {
	ctx, err := live.activeTurnContext(threadID, turnID)
	if err != nil {
		return nil, "", err
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	for conversation, thread := range live.conversationSessions {
		if thread == threadID {
			return ctx, contract.LogicalRuntimeSessionKey(conversation), nil
		}
	}
	return nil, "", fmt.Errorf("thread has no Engine conversation binding")
}

// A binding belongs to one live Agent and native thread. Its Done channel
// identifies the generation even if a replacement reuses every external ID.
type routeBinding struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func (s *liveSession) closeRoutes() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routesClosed = true
	for thread := range s.routeBindings {
		s.releaseRouteLocked(thread)
	}
}

func (s *liveSession) releaseRouteLocked(thread string) {
	if b, ok := s.routeBindings[thread]; ok {
		b.cancel()
		delete(s.routeBindings, thread)
	}
}

// AgentRouteContext resolves both lifetimes from the same live session.
func (r *Runtime) AgentRouteContext(agentID, threadID, turnID string) (context.Context, string, context.Context) {
	_, live, err := r.activeAgentSession(agentID)
	if err != nil {
		return nil, "", nil
	}
	return live.routeContext(threadID, turnID)
}

func (s *liveSession) routeContext(threadID, turnID string) (context.Context, string, context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routesClosed || strings.TrimSpace(threadID) == "" || strings.TrimSpace(turnID) == "" {
		return nil, "", nil
	}
	ctx, ok := s.turnContextLocked(threadID, turnID)
	// Membership identifies managed threads. The value only controls file delivery.
	if _, managed := s.filePublishingThreads[threadID]; !ok || !managed {
		return nil, "", nil
	}
	var conversation string
	found := false
	for key, thread := range s.conversationSessions {
		if thread != threadID {
			continue
		}
		if found {
			// Never choose a conversation by map iteration order.
			return nil, "", nil
		}
		conversation, found = contract.LogicalRuntimeSessionKey(key), true
	}
	if strings.TrimSpace(conversation) == "" {
		return nil, "", nil
	}
	if s.routeBindings == nil {
		s.routeBindings = make(map[string]routeBinding)
	}
	binding, ok := s.routeBindings[threadID]
	if !ok {
		binding.ctx, binding.cancel = context.WithCancel(context.Background())
		s.routeBindings[threadID] = binding
	}
	return ctx, conversation, binding.ctx
}

func (r *Runtime) activeAgentSession(agentID string) (*appServerManager, *liveSession, error) {
	manager, ok := r.currentSessionManager().(*appServerManager)
	if !ok {
		return nil, nil, fmt.Errorf("runtime is not active")
	}
	agentID = canonicalRuntimeAgentID(agentID)
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	for _, live := range manager.sessions {
		if live.spec.AgentID == agentID {
			return manager, live, nil
		}
	}
	return nil, nil, fmt.Errorf("Agent runtime is not active")
}

// CallPlatformFileTool uses the same file delivery/upload implementation as
// native dynamic tools after validating the Agent, thread and active turn.
// Its JSON result has the MCP tools/call result shape.
func (r *Runtime) CallPlatformFileTool(ctx context.Context, agentID, name, threadID, turnID string, args json.RawMessage) (json.RawMessage, error) {
	manager, live, err := r.activeAgentSession(agentID)
	if err != nil {
		return nil, err
	}
	turnCtx, _, err := live.agentTurnContext(threadID, turnID)
	if err != nil {
		return nil, err
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if turnCtx.Err() != nil {
		return nil, turnCtx.Err()
	}
	params, err := json.Marshal(appServerDynamicToolCallParams{
		ThreadID: threadID, TurnID: turnID, CallID: "mcp-" + rand.Text(), Tool: name, Arguments: args,
	})
	if err != nil {
		return nil, err
	}
	response, err := manager.handleAppServerDynamicToolCall(live.spec.RuntimeID, live, appServerServerRequest{Method: "item/tool/call", Params: params})
	if err != nil {
		return nil, err
	}
	result := response.(map[string]any)
	items := result["contentItems"].([]map[string]any)
	content := make([]map[string]any, 0, len(items))
	for _, item := range items {
		content = append(content, map[string]any{"type": "text", "text": item["text"]})
	}
	return json.Marshal(map[string]any{"content": content, "isError": result["success"] != true})
}
