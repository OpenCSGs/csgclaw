package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

// The desktop app hosts browser sessions in a WebContentsView and exposes only
// CDP method calls for the sessions it owns, over a loopback channel protected
// by a per-launch token. It never opens a browser-wide debugging port, so the
// Agent cannot reach the application window or any other Electron view.
const (
	desktopRPCEnv   = "CSGCLAW_DESKTOP_BROWSER_RPC"
	desktopTokenEnv = "CSGCLAW_DESKTOP_BROWSER_TOKEN"
)

type desktopClient struct {
	base  string
	token string
	http  *http.Client
}

func newDesktopClient() *desktopClient {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv(desktopRPCEnv)), "/")
	token := strings.TrimSpace(os.Getenv(desktopTokenEnv))
	if base == "" || token == "" {
		return nil
	}
	return &desktopClient{base: base, token: token, http: &http.Client{Timeout: 60 * time.Second}}
}

func (c *desktopClient) call(ctx context.Context, path string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("desktop browser host is unreachable: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &failure)
		if failure.Error == "" {
			failure.Error = fmt.Sprintf("desktop browser host returned HTTP %d", resp.StatusCode)
		}
		return errors.New(failure.Error)
	}
	if out == nil {
		return nil
	}
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

type desktopExecRequest struct {
	ID     string `json:"id"`
	URL    string `json:"url,omitempty"`
	Proxy  string `json:"proxy,omitempty"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

func (c *desktopClient) exec(ctx context.Context, id, pageURL, proxyURL, method string, params any, out any) error {
	request := desktopExecRequest{ID: id, URL: pageURL, Proxy: proxyURL, Method: method, Params: params}
	var response struct {
		Result json.RawMessage `json:"result"`
	}
	if err := c.call(ctx, "/v1/exec", request, &response); err != nil {
		return err
	}
	if out == nil || len(response.Result) == 0 {
		return nil
	}
	return json.Unmarshal(response.Result, out)
}

func (c *desktopClient) health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("desktop browser host is unreachable: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("desktop browser host returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// desktopHost drives one Electron WebContentsView. The view is created lazily by
// the desktop app on the first command, so a session can be opened by the Agent
// before the user's panel exists.
type desktopHost struct {
	client   *desktopClient
	id       string
	proxyURL string
	closed   bool
}

func newDesktopHost(client *desktopClient, id, proxyURL string) *desktopHost {
	return &desktopHost{client: client, id: id, proxyURL: proxyURL}
}

func (h *desktopHost) cdp(ctx context.Context, method string, params any, out any) error {
	if h.closed {
		return errors.New("browser session is closed")
	}
	return h.client.exec(ctx, h.id, "", h.proxyURL, method, params, out)
}

type desktopEvalResult struct {
	Result struct {
		Value json.RawMessage `json:"value"`
	} `json:"result"`
	ExceptionDetails *struct {
		Text string `json:"text"`
	} `json:"exceptionDetails"`
}

func (h *desktopHost) evaluate(ctx context.Context, expression string) (json.RawMessage, error) {
	var out desktopEvalResult
	params := map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true}
	if err := h.cdp(ctx, "Runtime.evaluate", params, &out); err != nil {
		return nil, err
	}
	if out.ExceptionDetails != nil {
		return nil, fmt.Errorf("browser page script failed: %s", out.ExceptionDetails.Text)
	}
	return out.Result.Value, nil
}

func (h *desktopHost) Info(ctx context.Context) (pageInfo, error) {
	value, err := h.evaluate(ctx, "({url: location.href, title: document.title})")
	if err != nil {
		return pageInfo{}, err
	}
	var info struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if err = json.Unmarshal(value, &info); err != nil {
		return pageInfo{}, err
	}
	return pageInfo{URL: info.URL, Title: info.Title}, nil
}

func (h *desktopHost) History(ctx context.Context) (*proto.PageGetNavigationHistoryResult, error) {
	out := &proto.PageGetNavigationHistoryResult{}
	if err := h.cdp(ctx, "Page.getNavigationHistory", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *desktopHost) FrameTree(ctx context.Context) (*proto.PageGetFrameTreeResult, error) {
	out := &proto.PageGetFrameTreeResult{}
	if err := h.cdp(ctx, "Page.getFrameTree", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *desktopHost) Accessibility(ctx context.Context) (*proto.AccessibilityGetFullAXTreeResult, error) {
	out := &proto.AccessibilityGetFullAXTreeResult{}
	if err := h.cdp(ctx, "Accessibility.getFullAXTree", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *desktopHost) Metrics(ctx context.Context) (*proto.PageGetLayoutMetricsResult, error) {
	out := &proto.PageGetLayoutMetricsResult{}
	if err := h.cdp(ctx, "Page.getLayoutMetrics", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *desktopHost) Viewport(ctx context.Context) (int, int, error) {
	metrics, err := h.Metrics(ctx)
	if err != nil {
		return 0, 0, err
	}
	if metrics.CSSLayoutViewport == nil {
		return 0, 0, errors.New("browser viewport metrics are unavailable")
	}
	return int(metrics.CSSLayoutViewport.ClientWidth), int(metrics.CSSLayoutViewport.ClientHeight), nil
}

func (h *desktopHost) Navigate(ctx context.Context, rawURL string) error {
	before, err := h.frameLoaderID(ctx)
	if err != nil {
		return err
	}
	var out struct {
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	if err = h.cdp(ctx, "Page.navigate", map[string]any{"url": rawURL}, &out); err != nil {
		return err
	}
	if out.ErrorText != "" {
		return fmt.Errorf("browser navigation failed: %s", out.ErrorText)
	}
	// Page.navigate returns the target loaderId for cross-document navigations
	// (including HTTP 3xx redirect chains) and omits it for same-document jumps.
	if out.LoaderID != "" {
		return h.waitForNavigation(ctx, proto.NetworkLoaderID(out.LoaderID), before)
	}
	return h.waitReady(ctx)
}

func (h *desktopHost) Reload(ctx context.Context) error {
	before, err := h.frameLoaderID(ctx)
	if err != nil {
		return err
	}
	if err = h.cdp(ctx, "Page.reload", nil, nil); err != nil {
		return err
	}
	return h.waitChanged(ctx, before)
}

func (h *desktopHost) HistoryNavigate(ctx context.Context, delta int) error {
	history, err := h.History(ctx)
	if err != nil {
		return err
	}
	index := history.CurrentIndex + delta
	if index < 0 || index >= len(history.Entries) {
		return nil
	}
	// Never step back onto a synthetic bootstrap about:blank entry.
	if delta < 0 && index == 0 && history.Entries[0].URL == "about:blank" {
		return nil
	}
	targetEntry := history.Entries[index]
	beforeLoader, err := h.frameLoaderID(ctx)
	if err != nil {
		return err
	}
	if err = h.cdp(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": targetEntry.ID}, nil); err != nil {
		return fmt.Errorf("navigate browser history: %w", err)
	}
	return h.waitHistoryNavigation(ctx, beforeLoader, targetEntry.ID, targetEntry.URL)
}

func (h *desktopHost) Wait(context.Context) error {
	// Every navigation above already waits for its document, so a generic wait
	// would only add latency to the Agent's input.
	return nil
}

func (h *desktopHost) frameLoaderID(ctx context.Context) (proto.NetworkLoaderID, error) {
	frame, err := h.FrameTree(ctx)
	if err != nil {
		return "", err
	}
	if frame.FrameTree == nil || frame.FrameTree.Frame == nil {
		return "", errors.New("browser main document is unavailable")
	}
	return frame.FrameTree.Frame.LoaderID, nil
}

func (h *desktopHost) waitForNavigation(ctx context.Context, target, before proto.NetworkLoaderID) error {
	for {
		current, err := h.frameLoaderID(ctx)
		if err != nil {
			if !isTransientNavigationError(err) {
				return err
			}
		} else if current != "" && (current == target || (before != "" && current != before)) {
			return h.waitReady(ctx)
		}
		if err = sleepContext(ctx, 40*time.Millisecond); err != nil {
			return err
		}
	}
}

func (h *desktopHost) waitChanged(ctx context.Context, before proto.NetworkLoaderID) error {
	for {
		current, err := h.frameLoaderID(ctx)
		if err != nil {
			if !isTransientNavigationError(err) {
				return err
			}
		} else if current != before && current != "" {
			return h.waitReady(ctx)
		}
		if err = sleepContext(ctx, 40*time.Millisecond); err != nil {
			return err
		}
	}
}

// waitHistoryNavigation handles both cross-document history traversals (where
// loaderId changes) and same-document traversals such as SPA history.pushState
// or hash jumps (where loaderId stays constant while the committed entry and
// location.href update).
func (h *desktopHost) waitHistoryNavigation(ctx context.Context, beforeLoader proto.NetworkLoaderID, targetEntryID int, targetURL string) error {
	for {
		current, err := h.frameLoaderID(ctx)
		if err != nil {
			if !isTransientNavigationError(err) {
				return err
			}
		} else if current != beforeLoader && current != "" {
			return h.waitReady(ctx)
		} else if history, histErr := h.History(ctx); histErr == nil &&
			history.CurrentIndex >= 0 &&
			history.CurrentIndex < len(history.Entries) &&
			history.Entries[history.CurrentIndex].ID == targetEntryID {
			if info, infoErr := h.Info(ctx); infoErr == nil && info.URL == targetURL {
				return h.waitReady(ctx)
			}
		}
		if err = sleepContext(ctx, 40*time.Millisecond); err != nil {
			return err
		}
	}
}

func (h *desktopHost) waitReady(ctx context.Context) error {
	for {
		value, err := h.evaluate(ctx, "document.readyState")
		if err != nil {
			if !isTransientNavigationError(err) {
				return err
			}
		} else {
			var state string
			if json.Unmarshal(value, &state) == nil && (state == "interactive" || state == "complete") {
				return nil
			}
		}
		if err = sleepContext(ctx, 40*time.Millisecond); err != nil {
			return err
		}
	}
}

func isTransientNavigationError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Execution context was destroyed") ||
		strings.Contains(msg, "Cannot find context with specified id") ||
		strings.Contains(msg, "Inspected target navigated or closed") ||
		strings.Contains(msg, "Debugger is not attached")
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// callOnNode resolves an accessibility node to a live DOM node and runs a
// function in the page with `this` bound to it.
func (h *desktopHost) callOnNode(ctx context.Context, backendNodeID int64, function string, args ...any) (json.RawMessage, bool, error) {
	var resolved struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := h.cdp(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": backendNodeID}, &resolved); err != nil {
		return nil, false, errStaleElement
	}
	if resolved.Object.ObjectID == "" {
		return nil, false, errStaleElement
	}
	parameters := make([]map[string]any, 0, len(args))
	for _, arg := range args {
		parameters = append(parameters, map[string]any{"value": arg})
	}
	var call struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	request := map[string]any{
		"objectId":            resolved.Object.ObjectID,
		"functionDeclaration": function,
		"arguments":           parameters,
		"returnByValue":       true,
		"awaitPromise":        true,
	}
	if err := h.cdp(ctx, "Runtime.callFunctionOn", request, &call); err != nil {
		return nil, false, err
	}
	if call.ExceptionDetails != nil {
		message := call.ExceptionDetails.Text
		if call.ExceptionDetails.Exception != nil && call.ExceptionDetails.Exception.Description != "" {
			message = strings.Split(call.ExceptionDetails.Exception.Description, "\n")[0]
		}
		return nil, false, errors.New(strings.TrimSpace(message))
	}
	return call.Result.Value, true, nil
}

func (h *desktopHost) boxCenter(ctx context.Context, backendNodeID int64) (float64, float64, error) {
	width, height, err := h.Viewport(ctx)
	if err != nil {
		return 0, 0, err
	}
	if width <= 0 || height <= 0 {
		return 0, 0, errors.New("browser viewport is not ready for clicking")
	}
	if err := h.cdp(ctx, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": backendNodeID}, nil); err != nil {
		return 0, 0, errStaleElement
	}
	var model struct {
		Model struct {
			Content []float64 `json:"content"`
		} `json:"model"`
	}
	if err := h.cdp(ctx, "DOM.getBoxModel", map[string]any{"backendNodeId": backendNodeID}, &model); err != nil {
		return 0, 0, errStaleElement
	}
	points := model.Model.Content
	if len(points) < 8 {
		return 0, 0, errStaleElement
	}
	minX, minY := points[0], points[1]
	maxX, maxY := points[0], points[1]
	for index := 2; index+1 < len(points); index += 2 {
		if points[index] < minX {
			minX = points[index]
		}
		if points[index] > maxX {
			maxX = points[index]
		}
		if points[index+1] < minY {
			minY = points[index+1]
		}
		if points[index+1] > maxY {
			maxY = points[index+1]
		}
	}
	if maxX-minX <= 0 || maxY-minY <= 0 {
		return 0, 0, errors.New("browser element has no clickable area")
	}
	x, y := (minX+maxX)/2, (minY+maxY)/2
	if x < 0 || y < 0 || x >= float64(width) || y >= float64(height) {
		return 0, 0, fmt.Errorf("browser element at (%.1f, %.1f) is outside the clickable viewport (%dx%d)", x, y, width, height)
	}
	return x, y, nil
}

func (h *desktopHost) mouse(ctx context.Context, eventType string, x, y float64, extra map[string]any) error {
	params := map[string]any{"type": eventType, "x": x, "y": y}
	for key, value := range extra {
		params[key] = value
	}
	return h.cdp(ctx, "Input.dispatchMouseEvent", params, nil)
}

func (h *desktopHost) Click(ctx context.Context, backendNodeID int64) error {
	x, y, err := h.boxCenter(ctx, backendNodeID)
	if err != nil {
		return err
	}
	return h.clickAt(ctx, x, y)
}

// clickAt runs the whole gesture as one composite command: the desktop app
// opens the input gate once for it, so a human-input re-lock cannot land
// between the press and the release.
func (h *desktopHost) clickAt(ctx context.Context, x, y float64) error {
	return h.cdp(ctx, "CsgClaw.click", map[string]any{"x": x, "y": y}, nil)
}

func (h *desktopHost) Pointer(ctx context.Context, x, y float64) error {
	return h.clickAt(ctx, x, y)
}

func (h *desktopHost) InsertText(ctx context.Context, text string) error {
	return h.cdp(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

// Fill mirrors the server-side behaviour: select the current value, then type
// the new one. Date-like inputs reject InsertText, so they use their native
// value setter and normal form events.
func (h *desktopHost) Fill(ctx context.Context, backendNodeID int64, text string) error {
	if err := h.cdp(ctx, "DOM.focus", map[string]any{"backendNodeId": backendNodeID}, nil); err != nil {
		return errStaleElement
	}
	value, ok, err := h.callOnNode(ctx, backendNodeID, "function(){ return this.tagName === 'INPUT' ? this.type : '' }")
	if err != nil {
		return err
	}
	var kind string
	if ok {
		_ = json.Unmarshal(value, &kind)
	}
	switch kind {
	case "date", "datetime-local", "time", "month", "week":
		_, ok, err = h.callOnNode(ctx, backendNodeID, dateSetter, strings.TrimSpace(text))
		if err != nil {
			return err
		}
		if !ok {
			return errStaleElement
		}
		return nil
	}
	if _, _, err = h.callOnNode(ctx, backendNodeID, selectAllText); err != nil {
		return err
	}
	if text == "" {
		if err = h.keyStroke(ctx, "Backspace"); err != nil {
			return err
		}
		return nil
	}
	return h.InsertText(ctx, text)
}

const selectAllText = `function(){
	const element = this;
	if (element.focus) element.focus();
	if (typeof element.select === 'function') element.select();
	else if (typeof element.setSelectionRange === 'function') element.setSelectionRange(0, (element.value || '').length);
	return true;
}`

const dateSetter = `function(value){
	const document = this.ownerDocument;
	const probe = document.createElement('input');
	probe.type = this.type;
	probe.value = value;
	if (probe.value !== value) throw new Error('Invalid ' + this.type + ' value; use the HTML ISO format');
	const window = document.defaultView;
	Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set.call(this, value);
	this.dispatchEvent(new window.Event('input', {bubbles: true}));
	this.dispatchEvent(new window.Event('change', {bubbles: true}));
	return true;
}`

const selectOption = `function(text){
	const options = Array.from(this.options || []);
	const match = options.find(function(option){ return option.text.trim() === text || option.value === text; });
	if (!match) return false;
	this.value = match.value;
	const window = this.ownerDocument.defaultView;
	this.dispatchEvent(new window.Event('input', {bubbles: true}));
	this.dispatchEvent(new window.Event('change', {bubbles: true}));
	return true;
}`

func (h *desktopHost) Select(ctx context.Context, backendNodeID int64, text string) error {
	value, ok, err := h.callOnNode(ctx, backendNodeID, selectOption, text)
	if err != nil {
		return err
	}
	var selected bool
	if ok {
		_ = json.Unmarshal(value, &selected)
	}
	if !selected {
		return errors.New("select option not found")
	}
	return nil
}

type keyStroke struct {
	key  string
	code string
	vk   int
	text string
}

var desktopKeys = map[string]keyStroke{
	"Enter":      {key: "Enter", code: "Enter", vk: 13, text: "\r"},
	"Tab":        {key: "Tab", code: "Tab", vk: 9, text: "\t"},
	"Escape":     {key: "Escape", code: "Escape", vk: 27},
	"Backspace":  {key: "Backspace", code: "Backspace", vk: 8},
	"Delete":     {key: "Delete", code: "Delete", vk: 46},
	"ArrowDown":  {key: "ArrowDown", code: "ArrowDown", vk: 40},
	"ArrowUp":    {key: "ArrowUp", code: "ArrowUp", vk: 38},
	"ArrowLeft":  {key: "ArrowLeft", code: "ArrowLeft", vk: 37},
	"ArrowRight": {key: "ArrowRight", code: "ArrowRight", vk: 39},
	"Space":      {key: " ", code: "Space", vk: 32, text: " "},
	"Home":       {key: "Home", code: "Home", vk: 36},
	"End":        {key: "End", code: "End", vk: 35},
	"PageDown":   {key: "PageDown", code: "PageDown", vk: 34},
	"PageUp":     {key: "PageUp", code: "PageUp", vk: 33},
}

func (h *desktopHost) Key(ctx context.Context, name string) error {
	return h.keyStroke(ctx, name)
}

func (h *desktopHost) keyStroke(ctx context.Context, name string) error {
	stroke, ok := desktopKeys[name]
	if !ok {
		return errUnsupportedKey
	}
	// One composite command keeps keyDown/keyUp inside a single input-gate
	// window; the desktop side adds the CDP event types.
	params := map[string]any{
		"key":                   stroke.key,
		"code":                  stroke.code,
		"windowsVirtualKeyCode": stroke.vk,
		"nativeVirtualKeyCode":  stroke.vk,
	}
	if stroke.text != "" {
		params["text"] = stroke.text
		params["unmodifiedText"] = stroke.text
	}
	return h.cdp(ctx, "CsgClaw.key", params, nil)
}

func (h *desktopHost) Scroll(ctx context.Context, dx, dy float64) error {
	width, height, err := h.Viewport(ctx)
	if err != nil {
		width, height = 800, 600
	}
	return h.mouse(ctx, "mouseWheel", float64(width)/2, float64(height)/2, map[string]any{"deltaX": dx, "deltaY": dy})
}

func (h *desktopHost) SetViewport(context.Context, int, int) error {
	// The desktop view is sized by the user's window; emulating another viewport
	// would reintroduce the cropping this design removes.
	return errDesktopViewport
}

func (h *desktopHost) Screenshot(ctx context.Context, full bool) ([]byte, error) {
	params := map[string]any{"format": "png", "fromSurface": true}
	if full {
		metrics, err := h.Metrics(ctx)
		if err != nil {
			return nil, err
		}
		if metrics.CSSContentSize == nil {
			return nil, errNoContentSize
		}
		size := metrics.CSSContentSize
		params["captureBeyondViewport"] = true
		params["clip"] = map[string]any{"x": size.X, "y": size.Y, "width": size.Width, "height": size.Height, "scale": 1}
	}
	var captured struct {
		Data string `json:"data"`
	}
	if err := h.cdp(ctx, "Page.captureScreenshot", params, &captured); err != nil {
		return nil, err
	}
	if captured.Data == "" {
		return nil, errors.New("browser screenshot is empty")
	}
	return base64.StdEncoding.DecodeString(captured.Data)
}

func (h *desktopHost) SetInputLock(ctx context.Context, locked bool) error {
	if h.closed {
		return nil
	}
	return h.client.call(ctx, "/v1/lock", map[string]any{"id": h.id, "locked": locked}, nil)
}

func (h *desktopHost) Close(ctx context.Context) error {
	if h.closed {
		return nil
	}
	h.closed = true
	return h.client.call(ctx, "/v1/close", map[string]any{"id": h.id}, nil)
}
