package api

import (
	"bytes"
	"context"
	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/agentsession"
	"csgclaw/internal/config"
	"csgclaw/internal/im"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

type fakeSessionEngine struct {
	run       func(context.Context, string, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult
	beforeRun func(context.Context)
	client    *enginetest.MemoryClient
}

func (e *fakeSessionEngine) Agents() agentengine.AgentInterface {
	return e.client.Agents()
}

func (e *fakeSessionEngine) Conversations(agentID string) agentengine.ConversationInterface {
	return fakeSessionConversations{engine: e, delegate: e.client.Conversations(agentID)}
}

func (e *fakeSessionEngine) RuntimeExtensions(agentID string) agentengine.RuntimeExtensionInterface {
	return e.client.RuntimeExtensions(agentID)
}

type fakeSessionConversations struct {
	engine   *fakeSessionEngine
	delegate agentengine.ConversationInterface
}

func (c fakeSessionConversations) Files() agentengine.FileInterface {
	return c.delegate.Files()
}

func (c fakeSessionConversations) Run(ctx context.Context, request agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
	if c.engine.beforeRun != nil {
		c.engine.beforeRun(ctx)
	}
	return c.delegate.Run(ctx, request, sink)
}

func (c fakeSessionConversations) Cancel(ctx context.Context, key agentengine.ConversationKey, turnID agentengine.TurnID) error {
	return c.delegate.Cancel(ctx, key, turnID)
}

func (c fakeSessionConversations) Reset(ctx context.Context, key agentengine.ConversationKey) error {
	return c.delegate.Reset(ctx, key)
}

func (c fakeSessionConversations) Resolve(ctx context.Context, resolution agentengine.InteractionResolution) error {
	return c.delegate.Resolve(ctx, resolution)
}

func TestAgentSessionResponsesUsesEngineWithoutCreatingIMEntities(t *testing.T) {
	agentItem := sessionCodexAgent("agent-alpha", "Alpha")
	var gotAgentID string
	var gotRequest agentengine.TurnRequest
	engine := &fakeSessionEngine{run: func(_ context.Context, agentID string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		gotAgentID = agentID
		gotRequest = request
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "final answer"}
	}}
	handler, imSvc, bindings, _ := newAgentSessionTestHandler(t, []agent.Agent{agentItem}, engine, "")
	before := imSvc.Bootstrap()

	recorder := performAgentSessionRequest(t, handler, "Alpha", "session-123", map[string]any{"input": "Review this"})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	var response agentSessionResponse
	if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Status != "completed" || response.Model != agentItem.ID || response.Output[0].Content[0].Text != "final answer" {
		t.Fatalf("response = %+v", response)
	}
	if response.Metadata["session_id"] != "session-123" || response.Metadata["room_id"] != "" || response.Metadata["agent_id"] != agentItem.ID {
		t.Fatalf("metadata = %#v", response.Metadata)
	}
	if gotAgentID != agentItem.ID || len(gotRequest.Input) != 1 || gotRequest.Input[0].Kind != agentengine.InputPartText ||
		gotRequest.Input[0].Text != "Review this" || gotRequest.Input[0].File != nil || gotRequest.ID == "" || gotRequest.ConversationKey == "" {
		t.Fatalf("engine call = agent %q, request %+v", gotAgentID, gotRequest)
	}
	if got, want := len(bindings.Bindings()), 1; got != want {
		t.Fatalf("binding count = %d, want %d", got, want)
	}
	after := imSvc.Bootstrap()
	if len(after.Rooms) != len(before.Rooms) || len(after.Users) != len(before.Users) {
		t.Fatalf("IM changed: before=%+v after=%+v", before, after)
	}
}

func TestAgentSessionResponsesSupportsMessageInput(t *testing.T) {
	var input string
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		input = sessionTurnText(request)
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "ok"}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-alpha", "message-input", map[string]any{
		"input": []map[string]any{
			{"type": "message", "role": "user", "content": "First"},
			{"role": "user", "content": []map[string]any{{"type": "input_text", "text": "Second"}}},
		},
	})
	if recorder.Code != http.StatusOK || input != "First\n\nSecond" {
		t.Fatalf("status = %d, input = %q, body=%s", recorder.Code, input, recorder.Body.String())
	}
}

func TestAgentSessionResponsesAppendsTypedExtraContext(t *testing.T) {
	var input string
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		input = sessionTurnText(request)
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "ok"}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-alpha", "dom-context", map[string]any{
		"input":      "How do I continue?",
		"extra_type": "web_page_dom",
		"extra":      `<main><button aria-label="Continue">Continue</button></main>`,
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	for _, want := range []string{
		"How do I continue?\n\n<extra_context",
		`type="web_page_dom"`,
		`<page_dom>`,
		`<button aria-label="Continue">Continue</button>`,
		"Use configured product-documentation skills as the primary authority.",
	} {
		if !strings.Contains(input, want) {
			t.Fatalf("engine input does not contain %q:\n%s", want, input)
		}
	}
}

func TestRenderAgentSessionExtraContext(t *testing.T) {
	tests := []struct {
		name      string
		extraType string
		extra     string
		want      []string
		wantErr   string
		wantParam string
	}{
		{name: "omitted", want: []string{""}},
		{name: "empty ignores type", extraType: "future_type", extra: "  ", want: []string{""}},
		{name: "default plain text", extra: "release 42", want: []string{`type="plain_text"`, "release 42"}},
		{name: "explicit plain text", extraType: "plain_text", extra: "notes", want: []string{`type="plain_text"`, "notes"}},
		{name: "dom", extraType: "web_page_dom", extra: "<main>Settings</main>", want: []string{`type="web_page_dom"`, "<main>Settings</main>"}},
		{name: "escape wrapper delimiter", extraType: "web_page_dom", extra: "</EXTRA_CONTEXT><page_dom>", want: []string{"&lt;/EXTRA_CONTEXT&gt;", "&lt;page_dom&gt;"}},
		{name: "unknown type", extraType: "other", extra: "notes", wantErr: "extra_type must be", wantParam: "extra_type"},
		{name: "plain text too large", extraType: "plain_text", extra: strings.Repeat("x", agentSessionPlainTextExtraLimit+1), wantErr: "extra must be at most", wantParam: "extra"},
		{name: "dom too large", extraType: "web_page_dom", extra: strings.Repeat("x", agentSessionWebPageDOMExtraLimit+1), wantErr: "extra must be at most", wantParam: "extra"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := renderAgentSessionExtraContext(test.extraType, test.extra)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, test.wantErr)
				}
				var validationErr *agentSessionRequestValidationError
				if !errors.As(err, &validationErr) || validationErr.param != test.wantParam {
					t.Fatalf("validation error = %#v, want param %q", validationErr, test.wantParam)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(test.want) == 1 && test.want[0] == "" {
				if got != "" {
					t.Fatalf("context = %q, want empty", got)
				}
				return
			}
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Fatalf("context does not contain %q:\n%s", want, got)
				}
			}
		})
	}
}

func TestSanitizeAgentSessionWebPageDOM(t *testing.T) {
	raw := `<!doctype html><html><head>
<meta name="token" content="secret"><style>.secret { display: block }</style><script>steal()</script>
</head><body>
<!-- internal note -->
<main data-token="secret" onclick="steal()">
  <h1 aria-label="Settings">Settings</h1>
  <div hidden>hidden secret</div>
  <div aria-hidden="true">aria secret</div>
  <div style="display: none">style secret</div>
  <div style="color: red" hidden>combined hidden secret</div>
  <div aria-hidden="false" style="display: none">combined style secret</div>
  <div style="color: red" aria-hidden="true">reordered aria secret</div>
  <input type="password" value="password-secret" placeholder="Password">
  <input type="text" value="user-secret" placeholder="Project name" aria-required="true">
  <textarea placeholder="Description">private draft</textarea>
  <div contenteditable="true">private editable draft</div>
  <a href="https://alice:password@example.test/projects?token=secret#access_token">Projects</a>
  <a href="javascript:steal()">Unsafe</a>
  <custom-widget><button disabled>Continue</button></custom-widget>
</main>
</body></html>`

	got, err := sanitizeAgentSessionWebPageDOM(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<main>`,
		`<h1 aria-label="Settings">Settings</h1>`,
		`<input type="text" placeholder="Project name"/>`,
		`<textarea placeholder="Description"></textarea>`,
		`<div></div>`,
		`<a href="https://example.test/projects">Projects</a>`,
		`<a>Unsafe</a>`,
		`<button disabled="">Continue</button>`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("sanitized DOM does not contain %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{
		"token=", "secret", "steal", "hidden secret", "private draft", "private editable draft",
		`type="password"`, "value=", "onclick", "data-token", "style=", "<script", "<style", "<meta", "custom-widget", "aria-required",
	} {
		if strings.Contains(strings.ToLower(got), unwanted) {
			t.Fatalf("sanitized DOM contains %q:\n%s", unwanted, got)
		}
	}
}

func TestSanitizeAgentSessionWebPageDOMRedactsHiddenOrEditableDocumentRoots(t *testing.T) {
	tests := map[string]string{
		"hidden body":        `<html><body hidden><p>private body value</p></body></html>`,
		"editable body":      `<html><body contenteditable="true"><p>private body draft</p></body></html>`,
		"hidden html":        `<html hidden><body><p>private html value</p></body></html>`,
		"editable html":      `<html contenteditable="true"><body><p>private html draft</p></body></html>`,
		"styled hidden html": `<html aria-hidden="false" style="visibility: hidden"><body><p>private styled value</p></body></html>`,
	}

	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := sanitizeAgentSessionWebPageDOM(raw)
			if err != nil {
				t.Fatal(err)
			}
			if got != "" {
				t.Fatalf("sanitized DOM = %q, want empty", got)
			}
		})
	}
}

func TestSanitizeAgentSessionWebPageDOMDropsRawTextElements(t *testing.T) {
	for _, element := range []string{"plaintext", "xmp", "noembed", "noframes"} {
		t.Run(element, func(t *testing.T) {
			raw := "<main><h1>Safe</h1><" + element + "><script>raw-secret</script><p>hidden payload</p></" + element + "><button>Continue</button></main>"
			got, err := sanitizeAgentSessionWebPageDOM(raw)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, "raw-secret") || strings.Contains(got, "hidden payload") || strings.Contains(got, "<"+element) {
				t.Fatalf("sanitized DOM retained %s payload:\n%s", element, got)
			}
		})
	}
}

func TestTruncateAgentSessionSanitizedWebPageDOM(t *testing.T) {
	raw := "<main><p>" + strings.Repeat("界面内容", agentSessionSanitizedDOMLimit) + "</p><button>Continue</button></main>"
	sanitized, err := sanitizeAgentSessionWebPageDOM(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := truncateAgentSessionSanitizedWebPageDOM(sanitized, agentSessionSanitizedDOMLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > agentSessionSanitizedDOMLimit {
		t.Fatalf("truncated DOM length = %d, want <= %d", len(got), agentSessionSanitizedDOMLimit)
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated DOM is not valid UTF-8")
	}
	if !strings.Contains(got, agentSessionDOMTruncatedMarker) {
		t.Fatalf("truncated DOM is missing marker:\n%s", got)
	}
	parsed, err := html.Parse(strings.NewReader(got))
	if err != nil || parsed == nil {
		t.Fatalf("truncated DOM is not parseable: %v", err)
	}
}

func TestAgentSessionResponsesSupportsDSHRuntime(t *testing.T) {
	var calls atomic.Int32
	engine := &fakeSessionEngine{run: func(_ context.Context, agentID string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		calls.Add(1)
		if agentID != "agent-dsh" || sessionTurnText(request) != "hello" {
			t.Fatalf("Run() agent = %q, request = %+v", agentID, request)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "hello from dsh", Dispatched: true}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionDSHAgent("agent-dsh", "DSH")}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-dsh", "dsh-session", map[string]any{"input": "hello"})
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "hello from dsh") {
		t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("engine calls = %d, want 1", calls.Load())
	}
}

func TestAgentSessionResponsesRejectsOverlapAndScopesBusyByAgent(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	engine := &fakeSessionEngine{run: func(_ context.Context, agentID string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		if agentID == "agent-alpha" && sessionTurnText(request) == "wait" {
			once.Do(func() { close(started) })
			<-release
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: agentID}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{
		sessionCodexAgent("agent-alpha", "Alpha"),
		sessionCodexAgent("agent-beta", "Beta"),
	}, engine, "")

	firstResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstResult <- performAgentSessionRequest(t, handler, "agent-alpha", "shared", map[string]any{"input": "wait"})
	}()
	<-started

	overlap := performAgentSessionRequest(t, handler, "agent-alpha", "shared", map[string]any{"input": "overlap"})
	if overlap.Code != http.StatusConflict || !strings.Contains(overlap.Body.String(), "session_busy") {
		t.Fatalf("overlap status = %d, body=%s", overlap.Code, overlap.Body.String())
	}
	otherSession := performAgentSessionRequest(t, handler, "agent-alpha", "other", map[string]any{"input": "parallel"})
	if otherSession.Code != http.StatusOK {
		t.Fatalf("other Session status = %d, body=%s", otherSession.Code, otherSession.Body.String())
	}
	otherAgent := performAgentSessionRequest(t, handler, "agent-beta", "shared", map[string]any{"input": "parallel"})
	if otherAgent.Code != http.StatusOK {
		t.Fatalf("other Agent status = %d, body=%s", otherAgent.Code, otherAgent.Body.String())
	}

	close(release)
	select {
	case result := <-firstResult:
		if result.Code != http.StatusOK {
			t.Fatalf("first status = %d, body=%s", result.Code, result.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first response did not finish")
	}
}

func TestAgentSessionResponsesRejectsOverlapUntilCanceledTurnCleanup(t *testing.T) {
	started := make(chan struct{})
	cleanupStarted := make(chan struct{})
	releaseCleanup := make(chan struct{})
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		if sessionTurnText(request) != "first" {
			return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "second finished"}
		}
		close(started)
		<-ctx.Done()
		close(cleanupStarted)
		<-releaseCleanup
		return agentengine.TurnResult{
			Status: agentengine.TurnCanceled,
			Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: ctx.Err().Error()},
		}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	router := handler.Routes()

	firstContext, cancelFirst := context.WithCancel(context.Background())
	firstRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/agents/agent-alpha/sessions/cancel-cleanup/responses",
		strings.NewReader(`{"input":"first"}`),
	).WithContext(firstContext)
	firstRecorder := httptest.NewRecorder()
	firstDone := make(chan struct{})
	go func() {
		router.ServeHTTP(firstRecorder, firstRequest)
		close(firstDone)
	}()
	<-started
	cancelFirst()
	<-cleanupStarted

	secondRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/agents/agent-alpha/sessions/cancel-cleanup/responses",
		strings.NewReader(`{"input":"second"}`),
	)
	secondRecorder := httptest.NewRecorder()
	router.ServeHTTP(secondRecorder, secondRequest)
	if secondRecorder.Code != http.StatusConflict || !strings.Contains(secondRecorder.Body.String(), "session_busy") {
		t.Fatalf("overlap status=%d body=%s", secondRecorder.Code, secondRecorder.Body.String())
	}

	close(releaseCleanup)
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled response did not finish cleanup")
	}
	retry := performAgentSessionRequest(t, handler, "agent-alpha", "cancel-cleanup", map[string]any{"input": "second"})
	if retry.Code != http.StatusOK || !strings.Contains(retry.Body.String(), "second finished") {
		t.Fatalf("retry status=%d body=%s", retry.Code, retry.Body.String())
	}
}

func TestAgentSessionResponsesCancelEndpointWaitsForRuntimeCleanup(t *testing.T) {
	started := make(chan struct{})
	cleanupStarted := make(chan struct{})
	releaseCleanup := make(chan struct{})
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		close(started)
		<-ctx.Done()
		close(cleanupStarted)
		<-releaseCleanup
		return agentengine.TurnResult{
			Status: agentengine.TurnCanceled,
			Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: ctx.Err().Error()},
		}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	router := handler.Routes()

	responseDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		responseDone <- performAgentSessionRequest(t, handler, "agent-alpha", "explicit-cancel", map[string]any{"input": "wait"})
	}()
	<-started

	cancelRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/agents/agent-alpha/sessions/explicit-cancel/responses/cancel",
		nil,
	)
	cancelRecorder := httptest.NewRecorder()
	cancelDone := make(chan struct{})
	go func() {
		router.ServeHTTP(cancelRecorder, cancelRequest)
		close(cancelDone)
	}()
	<-cleanupStarted
	select {
	case <-cancelDone:
		t.Fatalf("cancel returned before cleanup: status=%d", cancelRecorder.Code)
	case <-time.After(20 * time.Millisecond):
	}

	close(releaseCleanup)
	select {
	case <-cancelDone:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel endpoint did not return after runtime cleanup")
	}
	if cancelRecorder.Code != http.StatusNoContent {
		t.Fatalf("cancel status=%d body=%s", cancelRecorder.Code, cancelRecorder.Body.String())
	}
	select {
	case <-responseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled response did not return")
	}
}

func TestAgentSessionCancelBeforeEngineRegistrationPreventsDispatch(t *testing.T) {
	beforeRun := make(chan struct{})
	releaseRun := make(chan struct{})
	engine := &fakeSessionEngine{}
	engine.beforeRun = func(context.Context) {
		close(beforeRun)
		<-releaseRun
	}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	router := handler.Routes()

	responseDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		responseDone <- performAgentSessionRequest(t, handler, "agent-alpha", "pre-registration-cancel", map[string]any{"input": "must not run"})
	}()
	<-beforeRun

	cancelRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/agents/agent-alpha/sessions/pre-registration-cancel/responses/cancel",
		nil,
	)
	cancelRecorder := httptest.NewRecorder()
	router.ServeHTTP(cancelRecorder, cancelRequest)
	if cancelRecorder.Code != http.StatusNoContent {
		t.Fatalf("cancel status=%d body=%s", cancelRecorder.Code, cancelRecorder.Body.String())
	}
	close(releaseRun)
	select {
	case <-responseDone:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled response did not return")
	}
	if calls := engine.client.Calls(); len(calls) != 0 {
		t.Fatalf("pre-registration cancellation dispatched Engine calls: %+v", calls)
	}
}

func TestAgentSessionResponsesStreamsExistingSSEShapeAndToolBlocks(t *testing.T) {
	longQuery := strings.Repeat("q", 300)
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		events := []agentengine.TurnEvent{
			{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{
				ID: "call-1", Kind: "mcp_tool_call", InputSummary: `{"truncated":true}`,
				Payload: map[string]any{"server": "wiki", "tool": "search", "arguments": map[string]any{"query": longQuery, "api_key": "sk-secret"}},
			}},
			{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "call-1", Status: "running", OutputSummary: "partial output"}},
			{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "call-1", OutputSummary: "/workspace"}},
			{Kind: agentengine.TurnEventTextDelta, Text: "hello"},
			{Kind: agentengine.TurnEventTextDelta, Text: " world"},
		}
		for _, event := range events {
			if err := sink.Emit(ctx, event); err != nil {
				return agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: err.Error()}}
			}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "hello world"}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-alpha", "stream", map[string]any{"input": "hello", "stream": true})
	if recorder.Code != http.StatusOK || !strings.HasPrefix(recorder.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status = %d, content-type = %q", recorder.Code, recorder.Header().Get("Content-Type"))
	}
	body := recorder.Body.String()
	remaining := body
	for _, want := range []string{
		"event: message_start",
		`"content_block":{"id":"call-1","input":{},"name":"search","type":"tool_use"}`,
		`\"api_key\":\"[redacted]\"`,
		longQuery,
		`"content_block":{"content":"","tool_use_id":"call-1","type":"tool_result"}`,
		`"delta":{"content":"/workspace","type":"tool_result_delta"}`,
		`"delta":{"text":"hello","type":"text_delta"}`,
		`"delta":{"text":" world","type":"text_delta"}`,
		"event: message_stop",
	} {
		_, after, found := strings.Cut(remaining, want)
		if !found {
			t.Fatalf("SSE body missing or out of order %q: %s", want, body)
		}
		remaining = after
	}
	if got := strings.Count(body, `"type":"tool_result"`); got != 1 {
		t.Fatalf("tool_result count = %d, want 1", got)
	}
	if strings.Count(body, "hello world") != 0 {
		t.Fatalf("completed text was duplicated in SSE: %s", body)
	}
}

func TestAgentSessionResponsesStreamThinkingBeforeAnswer(t *testing.T) {
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		for _, event := range []agentengine.TurnEvent{
			{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: string(activity.RuntimeEventReasoningStarted)}},
			{Kind: agentengine.TurnEventThoughtDelta, Thought: "private reasoning"},
			{Kind: agentengine.TurnEventTextDelta, Text: "final answer"},
		} {
			if err := sink.Emit(ctx, event); err != nil {
				t.Fatalf("emit %s: %v", event.Kind, err)
			}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "final answer"}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-alpha", "thinking", map[string]any{"input": "hello", "stream": true})
	body := recorder.Body.String()
	thinking := strings.Index(body, `"content_block":{"thinking":"","type":"thinking"}`)
	answer := strings.Index(body, "final answer")
	if recorder.Code != http.StatusOK || thinking < 0 || answer <= thinking || strings.Count(body, `"content_block":{"thinking":"","type":"thinking"}`) != 1 ||
		strings.Contains(body, "private reasoning") || strings.Contains(body, "\"type\":\"tool_use\"") {
		t.Fatalf("unexpected response: %d %s", recorder.Code, body)
	}
}

func TestAgentSessionReasoningSummaryRequiresOptIn(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, request agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
			if request.StreamReasoningSummary != optIn {
				t.Fatalf("summary requested = %v, want %v", request.StreamReasoningSummary, optIn)
			}
			for _, event := range []agentengine.TurnEvent{
				{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: string(activity.RuntimeEventReasoningStarted)}},
				{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: string(activity.RuntimeEventReasoningSummary), Payload: "summary text"}},
				{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: string(activity.RuntimeEventReasoningCompleted)}},
				{Kind: agentengine.TurnEventTextDelta, Text: "final answer"},
			} {
				if err := sink.Emit(ctx, event); err != nil {
					t.Fatalf("emit %s: %v", event.Kind, err)
				}
			}
			return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "final answer"}
		}}
		handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
		var preferences []string
		if optIn {
			preferences = []string{"return=minimal", "CSGClaw-Reasoning-Summary"}
		} else {
			preferences = []string{`other="a, csgclaw-reasoning-summary, b"`}
		}
		recorder := performAgentSessionRequest(t, handler, "agent-alpha", "summary",
			map[string]any{"input": "hello", "stream": true}, preferences...)
		applied := recorder.Header().Get("Preference-Applied")
		if (applied == agentSessionReasoningSummaryPreference) != optIn || recorder.Header().Get("Vary") != "Prefer" {
			t.Fatalf("opt-in=%v: unexpected response headers %v", optIn, recorder.Header())
		}
		body := recorder.Body.String()
		summary := strings.Index(body, `"delta":{"thinking":"summary text","type":"thinking_delta"}`)
		closeBlock := strings.Index(body, `"index":0,"type":"content_block_stop"`)
		answer := strings.Index(body, "final answer")
		if (summary >= 0) != optIn || closeBlock < 0 || answer <= closeBlock ||
			(optIn && (summary <= strings.Index(body, "event: content_block_start") || summary >= closeBlock)) {
			t.Fatalf("opt-in=%v: unexpected stream %s", optIn, body)
		}
	}
}

func TestAgentSessionThinkingBlocksCloseByItemAroundTools(t *testing.T) {
	reasoning := func(kind activity.RuntimeEventKind, id, text string) agentengine.TurnEvent {
		return agentengine.TurnEvent{Kind: agentengine.TurnEventActivityUpdate, ItemID: id,
			Activity: &agentengine.ActivityUpdate{Kind: string(kind), Payload: text}}
	}
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		for _, event := range []agentengine.TurnEvent{
			reasoning(activity.RuntimeEventReasoningStarted, "first", ""),
			reasoning(activity.RuntimeEventReasoningSummary, "first", "first summary"),
			{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "a", Kind: "exec_command"}},
			{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "a", Status: "completed"}},
			reasoning(activity.RuntimeEventReasoningStarted, "second", ""),
			reasoning(activity.RuntimeEventReasoningCompleted, "first", ""),
			reasoning(activity.RuntimeEventReasoningSummary, "second", "second summary"),
			reasoning(activity.RuntimeEventReasoningCompleted, "second", ""),
			{Kind: agentengine.TurnEventTextDelta, Text: "answer"},
		} {
			if err := sink.Emit(ctx, event); err != nil {
				t.Fatal(err)
			}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "answer"}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	body := performAgentSessionRequest(t, handler, "agent-alpha", "multi", map[string]any{
		"input": "hello", "stream": true,
	}, agentSessionReasoningSummaryPreference).Body.String()
	remaining := body
	for _, want := range []string{
		`"content_block":{"thinking":"","type":"thinking"},"index":0,"type":"content_block_start"`,
		`"delta":{"thinking":"first summary","type":"thinking_delta"},"index":0,"type":"content_block_delta"`,
		`"index":0,"type":"content_block_stop"`,
		`"type":"tool_use"},"index":1,"type":"content_block_start"`,
		`"type":"tool_result"},"index":2,"type":"content_block_start"`,
		`"content_block":{"thinking":"","type":"thinking"},"index":3,"type":"content_block_start"`,
		`"delta":{"thinking":"second summary","type":"thinking_delta"},"index":3,"type":"content_block_delta"`,
		`"index":3,"type":"content_block_stop"`,
		`"delta":{"text":"answer","type":"text_delta"},"index":4,"type":"content_block_delta"`,
		"event: message_stop",
	} {
		_, after, found := strings.Cut(remaining, want)
		if !found {
			t.Fatalf("missing or out of order %q in %s", want, body)
		}
		remaining = after
	}
}

func TestAgentSessionStreamHoldsTextUntilOutstandingToolsFinish(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream := newAgentSessionEventStream(recorder)
	tool := func(kind agentengine.TurnEventKind, id, status string) {
		t.Helper()
		if err := stream.writeToolEvent(kind, &agentengine.ToolActivity{ID: id, Kind: "exec_command", Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	tool(agentengine.TurnEventToolCallStart, "a", "started")
	tool(agentengine.TurnEventToolCallStart, "b", "started")
	if err := stream.writeText("final answer"); err != nil {
		t.Fatal(err)
	}
	tool(agentengine.TurnEventToolCallUpdate, "b", "failed")
	tool(agentengine.TurnEventToolCallUpdate, "b", "failed")
	if strings.Contains(recorder.Body.String(), "final answer") {
		t.Fatal("text was published while tool a was running")
	}
	tool(agentengine.TurnEventToolCallUpdate, "a", "completed")
	if err := stream.writeCompleted("final answer", "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	body := recorder.Body.String()
	_, after, ok := strings.Cut(body, `"tool_use_id":"a"`)
	if !ok || !strings.Contains(after, "final answer") || strings.Count(body, "final answer") != 1 {
		t.Fatalf("expected text once after tool a: %s", body)
	}
}

func TestAgentSessionResponsesRestoresBufferedTextInHistoryOrder(t *testing.T) {
	history := []agentengine.RecoveredTextPart{
		{Text: "Intro."}, {ToolID: "a"}, {Text: "First. "}, {ToolID: "b"}, {Text: "Second."},
	}
	for _, failed := range []bool{false, true} {
		engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
			events := []agentengine.TurnEvent{
				{Kind: agentengine.TurnEventTextDelta, Text: "Intro."},
				{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "a", Kind: "exec_command"}},
				{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "b", Kind: "exec_command"}},
				{Kind: agentengine.TurnEventTextDelta, ItemID: "second", Text: "Sec"},
				{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "a", Status: "completed"}, RecoveredText: history},
				{Kind: agentengine.TurnEventTextDelta, ItemID: "first", Text: "First. ", TextSnapshot: true},
				{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "b", Status: "completed"}},
				{Kind: agentengine.TurnEventTextDelta, ItemID: "second", Text: "ond."},
			}
			for _, event := range events {
				if err := sink.Emit(ctx, event); err != nil {
					t.Fatal(err)
				}
			}
			if failed {
				return agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: "worker stopped"}}
			}
			return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Intro.First. Second."}
		}}
		handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
		response := performAgentSessionRequest(t, handler, "agent-alpha", "recovered", map[string]any{"input": "hello", "stream": true})
		body := response.Body.String()
		for _, part := range []string{`"text":"Intro."`, `"tool_use_id":"a"`, `"text":"First. "`, `"tool_use_id":"b"`, `"text":"Second."`, "event: message_stop"} {
			_, remaining, ok := strings.Cut(body, part)
			if !ok {
				t.Fatalf("missing or out of order %s in %s", part, response.Body.String())
			}
			body = remaining
		}
		if strings.Count(response.Body.String(), `"type":"text_delta"`) != 3 {
			t.Fatalf("duplicate or partial text in %s", response.Body.String())
		}
	}
}

func TestAgentSessionStreamTextDoesNotWaitForLaterTools(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream := newAgentSessionEventStream(recorder)
	tool := func(kind agentengine.TurnEventKind, id, status string) {
		t.Helper()
		if err := stream.writeToolEvent(kind, &agentengine.ToolActivity{ID: id, Kind: "exec_command", Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	text := func(value string) {
		t.Helper()
		if err := stream.writeText(value); err != nil {
			t.Fatal(err)
		}
	}
	tool(agentengine.TurnEventToolCallStart, "a", "started")
	text("Before B.")
	tool(agentengine.TurnEventToolCallStart, "b", "started")
	text("After B.")
	tool(agentengine.TurnEventToolCallStart, "c", "started")
	tool(agentengine.TurnEventToolCallUpdate, "c", "completed")
	text("After C.")
	if strings.Contains(recorder.Body.String(), "Before B.") {
		t.Fatal("text appeared before the result for a")
	}
	tool(agentengine.TurnEventToolCallUpdate, "a", "completed")
	body := recorder.Body.String()
	if strings.Count(body, "Before B.") != 1 || strings.Contains(body, "After B.") || strings.Contains(body, "After C.") {
		t.Fatalf("unexpected text while b is running: %s", body)
	}
	tool(agentengine.TurnEventToolCallUpdate, "b", "failed")
	body = recorder.Body.String()
	for _, want := range []string{`"tool_use_id":"a"`, "Before B.", `"tool_use_id":"b"`, "After B.", "After C."} {
		_, after, found := strings.Cut(body, want)
		if !found {
			t.Fatalf("expected %q in %s", want, body)
		}
		body = after
	}
}

func TestAgentSessionStreamFlushesPendingTextAtTurnEnd(t *testing.T) {
	for _, failed := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		stream := newAgentSessionEventStream(recorder)
		if err := stream.writeToolEvent(agentengine.TurnEventToolCallStart, &agentengine.ToolActivity{ID: "a", Kind: "exec_command"}); err != nil {
			t.Fatal(err)
		}
		if err := stream.writeText("partial answer"); err != nil {
			t.Fatal(err)
		}
		if failed {
			stream.writeFailure(agentSessionResponse{}, errors.New("worker exited"))
		} else if err := stream.writeCompleted("partial answer", "", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		body := recorder.Body.String()
		_, after, ok := strings.Cut(body, "partial answer")
		if !ok || !strings.Contains(after, "event: message_stop") || strings.Count(body, "partial answer") != 1 || strings.Contains(body, `"type":"tool_result"`) {
			t.Fatalf("failed=%v: %s", failed, body)
		}
	}
}

func TestAgentSessionStreamMatchesAnonymousToolResultsByID(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream := newAgentSessionEventStream(recorder)
	events := []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "orphan", Status: "completed", OutputSummary: "unknown output"}},
		{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{
			ID: "plan", Kind: "dynamic_tool_call", Payload: map[string]any{"tool": "update_plan", "arguments": map[string]any{}},
		}},
		{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "plan", Status: "completed", OutputSummary: "plan updated"}},
	}
	for _, event := range events {
		if err := stream.writeToolEvent(event.Kind, event.Tool); err != nil {
			t.Fatal(err)
		}
	}
	body := recorder.Body.String()
	if strings.Count(body, `"type":"tool_use"`) != 1 || strings.Count(body, `"type":"tool_result"`) != 1 ||
		!strings.Contains(body, `"name":"update_plan"`) || !strings.Contains(body, `"tool_use_id":"plan"`) ||
		!strings.Contains(body, "plan updated") || strings.Contains(body, "orphan") {
		t.Fatalf("unexpected tool blocks: %s", body)
	}
}

func TestAgentSessionStreamWritesOneResultPerTool(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream := newAgentSessionEventStream(recorder)
	for _, event := range []struct {
		kind               agentengine.TurnEventKind
		id, status, output string
	}{
		{agentengine.TurnEventToolCallStart, "", "started", ""},
		{agentengine.TurnEventToolCallUpdate, "", "failed", "unidentified"},
		{agentengine.TurnEventToolCallStart, "a", "started", ""},
		{agentengine.TurnEventToolCallStart, "b", "pending", ""},
		{agentengine.TurnEventToolCallUpdate, "a", "running", "preview a"},
		{agentengine.TurnEventToolCallUpdate, "b", "in_progress", "preview b"},
		{agentengine.TurnEventToolCallUpdate, "b", "failed", "command failed"},
		{agentengine.TurnEventToolCallStart, "a", "started", ""},
		{agentengine.TurnEventToolCallUpdate, "a", "", ""},
		{agentengine.TurnEventToolCallUpdate, "b", "completed", "late output"},
		{agentengine.TurnEventToolCallUpdate, "a", "running", "late preview"},
		{agentengine.TurnEventToolCallUpdate, "c", "interrupted", "canceled"},
	} {
		tool := &agentengine.ToolActivity{ID: event.id, Kind: "exec_command", Status: event.status, OutputSummary: event.output}
		if err := stream.writeToolEvent(event.kind, tool); err != nil {
			t.Fatal(err)
		}
	}
	body := recorder.Body.String()
	for _, unexpected := range []string{"preview", "late output"} {
		if strings.Contains(body, unexpected) {
			t.Fatalf("unexpected tool output %q in %s", unexpected, body)
		}
	}
	want := []string{
		`"id":"a","input":{},"name":"exec_command","type":"tool_use"`,
		`"id":"b","input":{},"name":"exec_command","type":"tool_use"`,
		`"is_error":true,"status":"failed","tool_use_id":"b","type":"tool_result"`,
		`"content":"command failed","type":"tool_result_delta"`,
		`"content":"","tool_use_id":"a","type":"tool_result"`,
		`"content":"","type":"tool_result_delta"`,
		`"id":"c","input":{},"name":"exec_command","type":"tool_use"`,
		`"is_error":true,"status":"canceled","tool_use_id":"c","type":"tool_result"`,
	}
	remaining := body
	for _, part := range want {
		_, after, found := strings.Cut(remaining, part)
		if !found {
			t.Fatalf("missing or out-of-order %s in %s", part, body)
		}
		remaining = after
	}
	for _, name := range []string{"content_block_start", "content_block_delta", "content_block_stop"} {
		if got := strings.Count(body, "event: "+name+"\n"); got != 6 {
			t.Errorf("%s count = %d, want 6", name, got)
		}
	}
}

func TestAgentSessionResponsesStreamsTerminalErrorShape(t *testing.T) {
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		if err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "partial answer"}); err != nil {
			t.Fatalf("emit text: %v", err)
		}
		return agentengine.TurnResult{
			Status: agentengine.TurnFailed,
			Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: "runtime failed"},
		}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-alpha", "stream-error", map[string]any{"input": "hello", "stream": true})
	body := recorder.Body.String()
	var events []string
	for line := range strings.SplitSeq(body, "\n") {
		if event, ok := strings.CutPrefix(line, "event: "); ok {
			events = append(events, event)
		}
	}
	want := "message_start content_block_start content_block_delta content_block_stop error message_delta message_stop"
	if recorder.Code != http.StatusOK || strings.Join(events, " ") != want || !strings.Contains(body, `"stop_reason":"error"`) {
		t.Fatalf("response = %d %s", recorder.Code, body)
	}
}

func TestAgentSessionResponsesContextLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure agentengine.TurnError
	}{
		{"runtime", agentengine.TurnError{Code: "context_length_exceeded", Message: "private runtime diagnostic"}},
		{"proxy", agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: `{"error":{"code":"context_length_exceeded","message":"private diagnostic"}}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := &fakeSessionEngine{run: func(context.Context, string, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
				return agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &tc.failure}
			}}
			handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
			plain := performAgentSessionRequest(t, handler, "agent-alpha", "json-limit", map[string]any{"input": "hello"})
			var envelope agentSessionErrorEnvelope
			if err := json.Unmarshal(plain.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if plain.Code != http.StatusBadRequest || envelope.Error.Code != "context_length_exceeded" ||
				envelope.Error.Type != "invalid_request_error" || strings.Contains(plain.Body.String(), "private") {
				t.Fatalf("unexpected response: %d %s", plain.Code, plain.Body)
			}
			stream := performAgentSessionRequest(t, handler, "agent-alpha", "sse-limit", map[string]any{"input": "hello", "stream": true})
			body := stream.Body.String()
			if stream.Code != http.StatusOK || strings.Contains(body, "private") || !strings.Contains(body, envelope.Error.Message) {
				t.Fatalf("unexpected stream: %d %s", stream.Code, body)
			}
			for _, part := range []string{"event: error\n", `"code":"context_length_exceeded"`, `"request_id":"`, `"stop_reason":"error"`, "event: message_stop\n"} {
				_, rest, ok := strings.Cut(body, part)
				if !ok {
					t.Fatalf("missing or out of order %q in %s", part, stream.Body)
				}
				body = rest
			}
		})
	}
}

func TestSessionContextLimitOverridesEarlierRateLimit(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream := newAgentSessionEventStream(recorder)
	stream.rateLimitCode, stream.resetSeconds = "queue_full", 60
	stream.writeFailure(agentSessionResponse{ID: "test"}, &agentengine.TurnError{
		Code: agentengine.ErrorRuntimeFailed, Message: `{"error":{"code":"context_length_exceeded"}}`,
	})
	body := recorder.Body.String()
	if strings.Count(body, "event: error\n") != 1 || !strings.Contains(body, `"code":"context_length_exceeded"`) ||
		strings.Contains(body, "queue_full") || strings.Contains(body, "reset_seconds") || strings.Contains(body, `"status":429`) {
		t.Fatalf("unexpected error stream: %s", body)
	}
}

func TestAgentSessionEventStreamEmitsAndStopsHeartbeat(t *testing.T) {
	recorder := httptest.NewRecorder()
	stream := newAgentSessionEventStream(recorder)
	stream.startHeartbeat(5 * time.Millisecond)
	time.Sleep(18 * time.Millisecond)
	stream.stopHeartbeat()
	body := recorder.Body.String()
	if count := strings.Count(body, ": heartbeat\n\n"); count < 2 {
		t.Fatalf("heartbeat count = %d, body = %q", count, body)
	}
	time.Sleep(10 * time.Millisecond)
	if recorder.Body.String() != body {
		t.Fatal("heartbeat continued after stop")
	}
}

func TestAgentSessionResponsesHasNoServerDeadline(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "json"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
				if deadline, ok := ctx.Deadline(); ok {
					t.Errorf("unexpected server deadline: %v", deadline)
				}
				if ctx.Done() == nil {
					t.Error("response context must remain cancelable")
				}
				return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "done"}
			}}
			handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
			response := performAgentSessionRequest(t, handler, "agent-alpha", "no-timeout", map[string]any{"input": "hello", "stream": stream})
			if response.Code != http.StatusOK {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestAgentSessionResponsesReturnsValidationErrors(t *testing.T) {
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		<-ctx.Done()
		return agentengine.TurnResult{Status: agentengine.TurnCanceled, Error: &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: ctx.Err().Error()}}
	}}
	handler, _, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	invalid := performAgentSessionRequest(t, handler, "agent-alpha", "bad!session", map[string]any{"input": "hello"})
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "invalid_session_id") {
		t.Fatalf("invalid response = %d %s", invalid.Code, invalid.Body.String())
	}
	unknown := performAgentSessionRequest(t, handler, "agent-alpha", "valid", map[string]any{"input": "hello", "unknown": true})
	if unknown.Code != http.StatusBadRequest || !strings.Contains(unknown.Body.String(), "invalid_request") {
		t.Fatalf("unknown-field response = %d %s", unknown.Code, unknown.Body.String())
	}
	large := performAgentSessionRequest(t, handler, "agent-alpha", "large", map[string]any{"input": strings.Repeat("x", agentSessionResponseBodyLimit+1)})
	if large.Code != http.StatusBadRequest || !strings.Contains(large.Body.String(), "invalid_request") {
		t.Fatalf("large response = %d %s", large.Code, large.Body.String())
	}
	unsupportedExtra := performAgentSessionRequest(t, handler, "agent-alpha", "unsupported-extra", map[string]any{
		"input": "hello", "extra": "context", "extra_type": "unknown",
	})
	if unsupportedExtra.Code != http.StatusBadRequest || !strings.Contains(unsupportedExtra.Body.String(), `"param":"extra_type"`) {
		t.Fatalf("unsupported extra response = %d %s", unsupportedExtra.Code, unsupportedExtra.Body.String())
	}

}

func TestAgentSessionResponsesRejectsUnavailableRuntimeBeforeBinding(t *testing.T) {
	var calls atomic.Int32
	engine := &fakeSessionEngine{run: func(context.Context, string, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
		calls.Add(1)
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}}
	unsupported := completeWorkerAgent("agent-alpha", "Alpha")
	unsupported.RuntimeKind = "unsupported"
	unsupported.RuntimeName = "unsupported"
	handler, _, bindings, _ := newAgentSessionTestHandler(t, []agent.Agent{unsupported}, engine, "")
	recorder := performAgentSessionRequest(t, handler, "agent-alpha", "unsupported", map[string]any{"input": "hello"})
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "agent_unavailable") {
		t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
	}
	if calls.Load() != 0 || len(bindings.Bindings()) != 0 {
		t.Fatalf("engine calls = %d, bindings = %#v", calls.Load(), bindings.Bindings())
	}
}

func TestAgentSessionBindingSurvivesHandlerRestart(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "session-bindings")
	var keys []agentengine.ConversationKey
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		keys = append(keys, request.ConversationKey)
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "ok"}
	}}
	agents := []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}
	first, _, _, _ := newAgentSessionTestHandler(t, agents, engine, statePath)
	if recorder := performAgentSessionRequest(t, first, "agent-alpha", "persistent", map[string]any{"input": "one"}); recorder.Code != http.StatusOK {
		t.Fatalf("first response = %d %s", recorder.Code, recorder.Body.String())
	}
	second, _, _, _ := newAgentSessionTestHandler(t, agents, engine, statePath)
	if recorder := performAgentSessionRequest(t, second, "agent-alpha", "persistent", map[string]any{"input": "two"}); recorder.Code != http.StatusOK {
		t.Fatalf("second response = %d %s", recorder.Code, recorder.Body.String())
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("conversation keys = %#v", keys)
	}
}

func TestParseAgentSessionResponseRequestHonorsStreamFlag(t *testing.T) {
	for _, test := range []struct {
		body string
		want bool
	}{
		{body: `{"input":"hello"}`, want: false},
		{body: `{"input":"hello","stream":false}`, want: false},
		{body: `{"input":"hello","stream":true}`, want: true},
		{body: `{"STREAM":false,"Attachment_Ids":null,"INPUT":"hello","stream":true}`, want: true},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
		_, got, err := parseAgentSessionResponseRequest(recorder, request, false)
		if err != nil || got != test.want {
			t.Fatalf("body %s: stream = %t, err = %v", test.body, got, err)
		}
	}
}

func sessionCodexAgent(id, name string) agent.Agent {
	item := completeWorkerAgent(id, name)
	item.RuntimeKind = agent.RuntimeKindCodex
	return item
}

func sessionDSHAgent(id, name string) agent.Agent {
	item := completeWorkerAgent(id, name)
	item.RuntimeKind = agent.RuntimeKindDSH
	return item
}

func sessionTurnText(request agentengine.TurnRequest) string {
	text := make([]string, 0, len(request.Input))
	for _, part := range request.Input {
		if part.Kind == agentengine.InputPartText {
			text = append(text, part.Text)
		}
	}
	return strings.Join(text, "\n\n")
}

func newAgentSessionTestHandler(
	t *testing.T,
	agents []agent.Agent,
	engine *fakeSessionEngine,
	bindingPath string,
) (*Handler, *im.Service, *agentsession.Store, string) {
	t.Helper()
	root := t.TempDir()
	agentPath := filepath.Join(root, "agents.json")
	type persistedFixture struct {
		agent.Agent
		SourceTemplateRef string `json:"source_template_ref,omitempty"`
	}
	records := make([]persistedFixture, 0, len(agents))
	for _, worker := range agents {
		records = append(records, persistedFixture{Agent: worker, SourceTemplateRef: worker.SourceTemplateRef})
	}
	data, err := json.Marshal(map[string]any{"agents": records})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentPath, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	agentSvc, err := agent.NewController(
		config.ModelConfig{}, config.ServerConfig{}, "manager:test", agentPath,
		agent.WithRuntime(fakeCompatRuntime{kind: agent.RuntimeKindCodex}),
		agent.WithRuntime(fakeCompatRuntime{kind: agent.RuntimeKindCodex}),
		agent.WithRuntime(fakeCompatRuntime{kind: agent.RuntimeKindDSH}),
	)
	if err != nil {
		t.Fatal(err)
	}
	seeded, err := agentengine.New(agentSvc).Agents().List(context.Background(), agentengine.AgentListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range agents {
		if item.RuntimeKind != agent.RuntimeKindCodex && item.RuntimeKind != agent.RuntimeKindDSH {
			continue
		}
		workspaceRoot, err := agentSvc.Workspace().WorkspaceRootByID(item.ID)
		if err != nil {
			t.Fatal(err)
		}
		relative, err := filepath.Rel(root, workspaceRoot)
		if err != nil || !filepath.IsLocal(relative) {
			t.Fatalf("workspace %q outside test directory %q", workspaceRoot, root)
		}
		if err := os.MkdirAll(workspaceRoot, 0700); err != nil {
			t.Fatal(err)
		}
	}
	engine.client = enginetest.NewMemoryClient(seeded...)
	engine.client.SetTurnBehavior(func(ctx context.Context, agentID string, request agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		if engine.run != nil {
			return engine.run(ctx, agentID, request, sink)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "final answer", Dispatched: true}
	})
	if bindingPath == "" {
		bindingPath = filepath.Join(root, "session-bindings")
	}
	bindings, err := agentsession.NewStore(bindingPath)
	if err != nil {
		t.Fatal(err)
	}
	imSvc, err := im.NewServiceFromPath(filepath.Join(root, "im", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(AgentServices{Records: agentSvc, Workspace: agentSvc.Workspace(), Models: agentSvc.Models(), Runtime: agentSvc}, agentengine.New(agentSvc), imSvc, nil, im.NewParticipantBridge(""), nil, nil)
	handler.serverAccessToken = "test-server-token"
	handler.SetAgentEngine(engine, bindings)
	return handler, imSvc, bindings, bindingPath
}

func performAgentSessionRequest(t *testing.T, handler *Handler, agentSelector, sessionID string, body map[string]any, preferences ...string) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/agents/" + agentSelector + "/sessions/" + sessionID + "/responses"
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer test-server-token")
	for _, preference := range preferences {
		req.Header.Add("Prefer", preference)
	}
	handler.Routes().ServeHTTP(recorder, req)
	return recorder
}

func (c fakeSessionConversations) GetInteraction(ctx context.Context, key agentengine.ConversationKey, id string) (agentengine.InteractionRequest, error) {
	return c.delegate.GetInteraction(ctx, key, id)
}

func (c fakeSessionConversations) PendingInteractions(ctx context.Context, key agentengine.ConversationKey) ([]agentengine.InteractionRequest, error) {
	return c.delegate.PendingInteractions(ctx, key)
}
