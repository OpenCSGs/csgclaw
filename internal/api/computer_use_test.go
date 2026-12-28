package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/app/runtimewiring"
	"csgclaw/internal/computeruse"
	"csgclaw/internal/im"
	agentruntime "csgclaw/internal/runtime"
	runtimedsh "csgclaw/internal/runtime/dsh"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Supply the fixture room in place of a live Codex or DSH session.
func registerDesktopFixture(h *Handler, room, agent string) {
	h.registerDesktopTool(agent, func(id, name string, _ *mcp.CallToolRequest, args map[string]any) error {
		return h.scopeAppPlatformRoomConversation(id, name, "csgclaw-im:fixture:room:"+room, "", args)
	})
}

func screenshotRevision(t *testing.T, result *mcp.CallToolResult, windowID uint32) uint64 {
	t.Helper()
	if result.StructuredContent != nil || len(result.Content) != 2 {
		t.Fatal("screenshot must deliver both PNG and metadata through MCP content")
	}
	image, ok := result.Content[0].(*mcp.ImageContent)
	if !ok || image.MIMEType != "image/png" || len(image.Data) == 0 {
		t.Fatal("missing screenshot")
	}
	var frame struct {
		Revision uint64  `json:"frame_revision"`
		Window   *uint32 `json:"window_id"`
	}
	text, ok := result.Content[1].(*mcp.TextContent)
	if !ok || json.Unmarshal([]byte(text.Text), &frame) != nil || frame.Revision == 0 {
		t.Fatal("missing frame revision")
	}
	if (frame.Window != nil) != (windowID != 0) || (frame.Window != nil && *frame.Window != windowID) {
		t.Fatal("unexpected screenshot window id")
	}
	return frame.Revision
}

func TestComputerUseManagedDesktopWithCuaDriver(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed desktop is Linux-only")
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CSGCLAW_CUA_DRIVER", path)
	t.Setenv("CSGCLAW_COMPUTER_USE_LAUNCHER", "/fixture/desktop-launcher")
	h := &Handler{}
	if h.computerUse() == nil {
		t.Fatal("managed desktop should register with Cua Driver")
	}
	t.Cleanup(h.CloseComputerUse)
}

type computerUseTestDriver struct {
	commands       []computeruse.Command
	replacedWindow bool
	failCapture    bool
}

const computerUseTestSelection = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const computerUseTestWindowShare = `{"action":"share","window_id":42,"window_selection":"` + computerUseTestSelection + `"}`

func (d *computerUseTestDriver) Execute(_ context.Context, cmd computeruse.Command) ([]byte, error) {
	d.commands = append(d.commands, cmd)
	if cmd.Action == "list_windows" {
		return []byte(`[{"id":42,"title":"Test window","app":"Editor","bounds":[10,20,300,200],"frontmost":true,"app_active":true,"selection":"` + computerUseTestSelection + `"}]`), nil
	}
	if cmd.Action == "bind_window" && d.replacedWindow {
		return nil, computeruse.ErrWindowGone
	}
	if cmd.Action == "screenshot" {
		if d.failCapture {
			return nil, computeruse.ErrScreenPermission
		}
		if cmd.WindowID != 0 {
			return []byte("[10,20,300,200]\ntest screenshot"), nil
		}
		return []byte("test screenshot"), nil
	}
	return nil, nil
}

// newDesktopOperatorRequest builds a request from the local management client:
// a loopback peer with a matching same-origin Host and Origin, and no
// Authorization header, which is exactly what the embedded Web UI sends.
func newDesktopOperatorRequest(method, url, body string) *http.Request {
	r := httptest.NewRequest(method, url, bytes.NewBufferString(body))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Host = "127.0.0.1:18080"
	r.Header.Set("Origin", "http://127.0.0.1:18080")
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestComputerUseRoomPreview(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "1ms")
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(driver)
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	router := h.Routes()
	path := "/api/v1/rooms/" + room.ID + "/computer-use"
	send := func(method, suffix, body, share string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := newDesktopOperatorRequest(method, path+suffix, body)
		r.Header.Set(desktopShareHeader, share)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, suffix, w.Code, status, w.Body.String())
		}
		return w
	}

	registerDesktopFixture(h, room.ID, "agent-dev")
	registerDesktopFixture(h, room.ID, "agent-outsider")
	client := taskMCPClient(t, h, "agent-dev")
	outsider := taskMCPClient(t, h, "agent-outsider")
	args := map[string]any{"room_id": room.ID, "action": "screenshot"}
	denyTaskTool(t, client, "computer_use", args)
	send(http.MethodPost, "", `{"action":"share"}`, "", 200)
	send(http.MethodPost, "", `{"action":"share"}`, "", 200)
	denyTaskTool(t, outsider, "computer_use", args)
	result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "computer_use", Arguments: args})
	if err != nil || result.IsError {
		t.Fatalf("screenshot: result=%+v err=%v", result, err)
	}
	if got, want := driver.commands[len(driver.commands)-1].ExpectedShare, h.computerUseSession.State(room.ID).ShareID; got == "" || got != want {
		t.Fatalf("Agent screenshot share ID = %q, want %q", got, want)
	}
	image, ok := result.Content[0].(*mcp.ImageContent)
	if !ok || image.MIMEType != "image/png" || string(image.Data) != "test screenshot" {
		t.Fatalf("unexpected screenshot content: %+v", result.Content)
	}

	count := len(driver.commands)
	agentView := func(share, since string) *httptest.ResponseRecorder {
		r := newDesktopOperatorRequest(http.MethodGet, path+"?frame=1&view=agent&since="+since, "")
		r.Header.Set(desktopShareHeader, share)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	shareID := h.computerUseSession.State(room.ID).ShareID
	denyTaskTool(t, client, "computer_use", map[string]any{"room_id": room.ID, "action": "record_start"})
	t.Setenv("CSGCLAW_RECORD_FFMPEG", "")
	if runtime.GOOS == "darwin" {
		send(http.MethodPost, "", `{"action":"record_start"}`, shareID, 422)
		send(http.MethodPost, "", `{"action":"record_status"}`, "stale", 409)
		send(http.MethodPost, "", `{"action":"record_status"}`, shareID, 200)
	} else {
		send(http.MethodPost, "", `{"action":"record_start"}`, shareID, 403)
	}
	req := newDesktopOperatorRequest(http.MethodPost, path, `{"action":"record_start"}`)
	req.Header.Set(desktopShareHeader, shareID)
	req.Header.Set("X-Forwarded-For", "192.0.2.1")
	denied := httptest.NewRecorder()
	router.ServeHTTP(denied, req)
	if denied.Code != 403 {
		t.Fatal("forwarded recording request accepted")
	}
	view := agentView(shareID, "0")
	var meta computeruse.AgentPreview
	if view.Code != 200 || view.Body.String() != "test screenshot" || json.Unmarshal([]byte(view.Header().Get("X-CSGClaw-Agent-Preview")), &meta) != nil || meta.Revision == 0 || len(meta.Actions) != 1 {
		t.Fatal("expected agent screenshot and activity")
	}
	if agentView(shareID, fmt.Sprint(meta.Revision)).Code != 204 || agentView("stale", "0").Code != 409 || len(driver.commands) != count {
		t.Fatal("unexpected agent preview refresh or desktop capture")
	}

	send(http.MethodGet, "?frame=1", "", shareID, 400)
	for _, action := range []string{"takeover", "renew_control", "release", "click", "type", "clipboard_read"} {
		send(http.MethodPost, "", fmt.Sprintf(`{"action":%q}`, action), shareID, 400)
	}
	if len(driver.commands) != count {
		t.Fatal("operator input reached driver")
	}
	var unchanged map[string]any
	callTaskTool(t, client, "computer_use", map[string]any{"room_id": room.ID, "action": "screenshot", "frame_revision": meta.Revision}, &unchanged)
	if unchanged["unchanged"] != true || unchanged["image_bytes"] != float64(0) {
		t.Fatalf("repeated screenshot: %v", unchanged)
	}
	var windows []map[string]any
	callTaskTool(t, client, "computer_use", map[string]any{"room_id": room.ID, "action": "list_windows"}, &windows)
	if len(windows) != 1 || windows[0]["app"] != "Editor" || windows[0]["frontmost"] != true || windows[0]["app_active"] != true || windows[0]["bounds"] == nil || windows[0]["selection"] != nil {
		t.Fatalf("unexpected agent window metadata: %v", windows)
	}
	args["action"] = "click"
	args["x"], args["y"] = 10, 10
	args["frame_revision"] = screenshotRevision(t, result, 0)
	var outcome map[string]any
	callTaskTool(t, client, "computer_use", args, &outcome)
	if outcome["frame_revision"] == nil || outcome["effect"] != "dispatched" || outcome["verified"] != false || outcome["ok"] != nil {
		t.Fatalf("unverified click reported success: %v", outcome)
	}
	denyTaskTool(t, client, "computer_use", args)
	send(http.MethodPost, "", `{"action":"recheck_input"}`, "stale", 409)
	frame, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "computer_use", Arguments: map[string]any{"room_id": room.ID, "action": "screenshot"}})
	if err != nil {
		t.Fatal(err)
	}
	scroll := map[string]any{"room_id": room.ID, "action": "scroll", "delta_y": -4, "frame_revision": screenshotRevision(t, frame, 0)}
	denyTaskTool(t, client, "computer_use", scroll)
	scroll["x"], scroll["y"] = 10, 150
	scroll["capture_after"] = false
	callTaskTool(t, client, "computer_use", scroll, nil)
	last := driver.commands[len(driver.commands)-1]
	if last.DeltaY == nil || *last.DeltaY != -4 || last.X != 10 || last.Y != 150 {
		t.Fatal("lost scroll amount or coordinates")
	}
	denyTaskTool(t, client, "computer_use", scroll)
	frame, err = client.CallTool(t.Context(), &mcp.CallToolParams{Name: "computer_use", Arguments: map[string]any{"room_id": room.ID, "action": "screenshot"}})
	if err != nil {
		t.Fatal(err)
	}
	old := screenshotRevision(t, frame, 0)
	args["capture_after"], args["frame_revision"] = true, old
	var after map[string]any
	callTaskTool(t, client, "computer_use", args, &after)
	if after["screen_changed"] != false || after["verified"] != false || after["effect"] != "dispatched" || after["unchanged"] != true || after["image_bytes"] != float64(0) || after["frame_revision"].(float64) <= float64(old) {
		t.Fatalf("bad capture_after response: %v", after)
	}
	denyTaskTool(t, client, "computer_use", args)
	args["frame_revision"] = after["frame_revision"]
	driver.failCapture = true
	var failed map[string]any
	callTaskTool(t, client, "computer_use", args, &failed)
	if failed["effect"] != "dispatched" || failed["capture_failed"] != true || failed["frame_revision"] != nil {
		t.Fatalf("lost action on capture failure: %v", failed)
	}
	send(http.MethodPost, "", `{"action":"stop"}`, "", 409)
	send(http.MethodPost, "", `{"action":"stop"}`, shareID, 200)
	denyTaskTool(t, client, "computer_use", args)
}

func TestComputerUseShareRequestCard(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	h.imBus = im.NewBus()
	events, unsubscribe := h.imBus.Subscribe()
	defer unsubscribe()
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(&computerUseTestDriver{})
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop approval", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "1ms")
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	denyTaskTool(t, client, "computer_use", map[string]any{"room_id": room.ID, "action": "screenshot"})

	// The card has to reach the open chat while the tool call is waiting, and it
	// must never wake an Agent through participant routing.
	select {
	case event := <-events:
		if event.Type != im.EventTypeMessageCreated || event.RoomID != room.ID || event.Message == nil {
			t.Fatalf("unexpected desktop approval event: %+v", event)
		}
		if !event.SkipParticipantRouting {
			t.Fatal("the desktop approval card must skip participant routing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the desktop approval card was never broadcast")
	}

	messages, err := h.im.ListMessages(room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("desktop approval card count = %d, want 2", len(messages))
	}
	var card struct {
		Type    string `json:"type"`
		Actions []struct {
			ID    string `json:"id"`
			Style string `json:"style"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(messages[1].Content), &card); err != nil {
		t.Fatal(err)
	}
	if card.Type != "csgclaw.action_card" || len(card.Actions) != 2 {
		t.Fatalf("unexpected desktop approval card: %s", messages[1].Content)
	}
	if card.Actions[0].ID != computerUseShareAction || card.Actions[1].ID != computerUseDenyAction || card.Actions[1].Style != "danger" {
		t.Fatalf("unexpected desktop approval actions: %+v", card.Actions)
	}
	csgclaw, ok := messages[1].Metadata["csgclaw"].(map[string]any)
	if !ok {
		t.Fatal("desktop approval card is missing CSGClaw metadata")
	}
	if csgclaw["delivery_kind"] != "computer_use_request" {
		t.Fatalf("desktop approval delivery_kind = %v", csgclaw["delivery_kind"])
	}
	request, ok := csgclaw["computer_use_request"].(map[string]any)
	if !ok {
		t.Fatal("desktop approval card is missing desktop request metadata")
	}
	if request["status"] != "expired" {
		t.Fatalf("expected expired card: %v", request)
	}
	requestID, _ := request["request_id"].(string)
	if requestID == "" {
		t.Fatal("desktop approval card is missing its request id")
	}
	if request["room_id"] != room.ID || request["agent_id"] != "agent-dev" {
		t.Fatalf("desktop request metadata = %+v", request)
	}
	// The card is attributed to the requesting Agent so the user can see who asked.
	if want := h.im.ResolveUserID(h.agentPlatformParticipant("agent-dev")); messages[1].SenderID != want {
		t.Fatalf("desktop approval card sender = %q, want the requesting agent %q", messages[1].SenderID, want)
	}

}

// TestComputerUseShareCardIsIdempotent keeps concurrent tool calls in one chat
// sharing a single live card instead of spamming the conversation.
func TestComputerUseShareCardIsIdempotent(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "30s")
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(&computerUseTestDriver{})
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop dedupe", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := h.requestComputerUseShare(room.ID, "agent-dev")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := h.requestComputerUseShare(room.ID, "agent-dev")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Fatalf("a live desktop request was replaced: %q != %q", second.ID, first.ID)
	}
	messages, err := h.im.ListMessages(room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("desktop approval card count = %d, want 2", len(messages))
	}
	// An unidentified retry from this agent must not post another card.
	if err := h.computerUseApprovals.deny(first.ID, room.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.requestComputerUseShare(room.ID, "agent-dev"); !errors.Is(err, errDesktopStopped) {
		t.Fatalf("retry after denial: %v", err)
	}
	if messages, err = h.im.ListMessages(room.ID); err != nil || len(messages) != 2 {
		t.Fatalf("unexpected cards: %d, %v", len(messages), err)
	}
}

// TestComputerUseDeclineFlow covers the decline button: the user refuses in the
// chat, the waiting tool call reports the refusal, and the desktop is untouched.
func TestComputerUseDeclineFlow(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "5s")
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(driver)
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop decline", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	args := map[string]any{"room_id": room.ID, "action": "screenshot"}

	toolDone := make(chan *mcp.CallToolResult, 1)
	go func() {
		result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "computer_use", Arguments: args})
		if err != nil {
			result = &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
		}
		toolDone <- result
	}()

	requestID := waitForDesktopRequestID(t, h, room.ID)
	url := "/api/v1/rooms/" + room.ID + "/computer-use"
	r := newDesktopOperatorRequest(http.MethodPost, url, `{"action":"deny","approval_id":"`+requestID+`"}`)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "declined") {
		t.Fatalf("decline: got %d %s", w.Code, w.Body.String())
	}

	select {
	case result := <-toolDone:
		if !result.IsError {
			t.Fatalf("a declined desktop request still returned a result: %+v", result)
		}
		text, _ := result.Content[0].(*mcp.TextContent)
		if text == nil || !strings.Contains(text.Text, "declined") {
			t.Fatalf("declined desktop request error = %+v", result.Content)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the declined desktop request never released the tool call")
	}
	if len(driver.commands) != 0 {
		t.Fatalf("a declined request reached the desktop driver: %+v", driver.commands)
	}

	assertDesktopCardStatus(t, h, room.ID, "rejected")
	// The declined card cannot be approved afterwards.
	w = httptest.NewRecorder()
	h.Routes().ServeHTTP(w, newDesktopOperatorRequest(http.MethodPost, url, `{"action":"share","approval_id":"`+requestID+`"}`))
	if w.Code != http.StatusConflict {
		t.Fatalf("answering a declined card twice: got %d, want 409: %s", w.Code, w.Body.String())
	}
}

// TestComputerUseExpiredApproval checks that a card left unanswered until the
// tool call gives up can no longer open the desktop.
func TestComputerUseExpiredApproval(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "1ms")
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(driver)
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop expiry", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	denyTaskTool(t, client, "computer_use", map[string]any{"room_id": room.ID, "action": "screenshot"})

	requestID := waitForDesktopRequestID(t, h, room.ID)
	url := "/api/v1/rooms/" + room.ID + "/computer-use"
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, newDesktopOperatorRequest(http.MethodPost, url, `{"action":"share","approval_id":"`+requestID+`"}`))
	if w.Code != http.StatusConflict {
		t.Fatalf("late card click: got %d, want 409: %s", w.Code, w.Body.String())
	}
	if code := apiErrorCode(t, w.Body.String()); code != "desktop_approval_invalid" {
		t.Fatalf("late card click error code = %q", code)
	}
	w = httptest.NewRecorder()
	h.Routes().ServeHTTP(w, newDesktopOperatorRequest(http.MethodPost, url, `{"action":"extend_approval","approval_id":"`+requestID+`"}`))
	if w.Code != http.StatusConflict {
		t.Fatalf("late extension: %d %s", w.Code, w.Body)
	}
	denyTaskTool(t, client, "computer_use", map[string]any{"room_id": room.ID, "action": "screenshot"})
	messages, err := h.im.ListMessages(room.ID)
	if err != nil || len(messages) != 2 {
		t.Fatalf("automatic retry posted another card: %d messages, error %v", len(messages), err)
	}
	if len(driver.commands) != 0 || h.computerUse().State(room.ID).Shared {
		t.Fatal("a stale desktop card must not start a share")
	}
}

// TestComputerUseRejectsAgentOperators proves an Agent can never approve its own
// desktop access, even when the server runs without authentication.
func TestComputerUseRejectsAgentOperators(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "1ms")
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(&computerUseTestDriver{})
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Self approval", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	url := "/api/v1/rooms/" + room.ID + "/computer-use"
	send := func(mutate func(*http.Request), status int) *httptest.ResponseRecorder {
		t.Helper()
		r := newDesktopOperatorRequest(http.MethodPost, url, `{"action":"share"}`)
		mutate(r)
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("got %d, want %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	// An Agent credential never reaches the desktop endpoint at all.
	send(func(r *http.Request) { r.Header.Set("Authorization", "Bearer agent.dev-secret") }, http.StatusUnauthorized)
	send(func(r *http.Request) { r.Header.Set("X-CSGClaw-Caller-Agent", "agent-dev") }, http.StatusForbidden)
	// A cross-origin browser cannot drive the desktop endpoint.
	send(func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden)
	// A browser without Fetch Metadata cannot send a simple cross-origin write.
	send(func(r *http.Request) {
		r.Header.Set("Origin", "https://other.example")
		r.Header.Set("Content-Type", "text/plain")
	}, http.StatusUnsupportedMediaType)
	// A gateway may rewrite the upstream host or terminate TLS.
	send(func(r *http.Request) {
		r.RemoteAddr = "192.0.2.1:1234"
		r.Host = "csgclaw:18080"
		r.Header.Set("Origin", "https://desktop.example")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}, http.StatusOK)

}

// waitForDesktopRequestID reads the request id from the approval card the server
// posted to the chat, which is the only way a card click can be authorized.
func waitForDesktopRequestID(t *testing.T, h *Handler, room string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		messages, err := h.im.ListMessages(room)
		if err != nil {
			t.Fatal(err)
		}
		for _, message := range messages {
			csgclaw, _ := message.Metadata["csgclaw"].(map[string]any)
			request, _ := csgclaw["computer_use_request"].(map[string]any)
			if id, _ := request["request_id"].(string); id != "" {
				return id
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no desktop approval card appeared in the chat")
			return ""
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func apiErrorCode(t *testing.T, body string) string {
	t.Helper()
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode API error %q: %v", body, err)
	}
	return payload.Error.Code
}

func TestComputerUseWindowShareAuthorization(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "1ms")
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(driver)
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Window scope", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	router := h.Routes()
	url := "/api/v1/rooms/" + room.ID + "/computer-use"
	send := func(method, suffix, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := newDesktopOperatorRequest(method, url+suffix, body)
		if body == `{"action":"stop"}` {
			r.Header.Set(desktopShareHeader, h.computerUseSession.State(room.ID).ShareID)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("got %d, want %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	send(http.MethodPost, "", `{"action":"share","window_id":42}`, 400)
	send(http.MethodPost, "", `{"action":"list_windows"}`, 200)
	driver.replacedWindow = true
	stale := send(http.MethodPost, "", computerUseTestWindowShare, 409)
	if code := apiErrorCode(t, stale.Body.String()); code != "desktop_window_selection_changed" {
		t.Fatalf("unexpected stale selection error: %s", code)
	}
	if session := h.computerUseSession.State(room.ID); session.Shared {
		t.Fatal("replacement window was shared")
	}
	driver.replacedWindow = false
	send(http.MethodPost, "", `{"action":"list_windows"}`, 200)
	send(http.MethodPost, "", computerUseTestWindowShare, 200)
	send(http.MethodGet, "?frame=1", "", 400)
	start := len(driver.commands)
	for _, args := range []map[string]any{
		{"action": "screenshot"}, {"action": "screenshot", "window_id": 43}, {"action": "list_windows"},
		{"action": "activate_window", "window_id": 43}, {"action": "clipboard_read"}, {"action": "key", "keys": []string{"tab"}},
	} {
		args["room_id"] = room.ID
		denyTaskTool(t, client, "computer_use", args)
	}
	if len(driver.commands) != start {
		t.Fatal("an unauthorized action reached the desktop driver")
	}
	args := map[string]any{"room_id": room.ID, "action": "screenshot", "window_id": 42}
	result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "computer_use", Arguments: args})
	if err != nil || result.IsError {
		t.Fatalf("shared screenshot: %+v %v", result, err)
	}
	args["action"] = "click"
	args["x"], args["y"] = 10, 10
	args["frame_revision"] = screenshotRevision(t, result, 42)
	callTaskTool(t, client, "computer_use", args, nil)
	send(http.MethodPost, "", `{"action":"stop"}`, 200)
	denyTaskTool(t, client, "computer_use", args)
}

func TestComputerUsePlatformToolAutoRegistration(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.appPlatformAgents = map[string]string{}
	const id = "agent-manager"
	records := h.svc.(appTaskTestRecords).records
	manager := records[id]
	manager.RuntimeKind = agent.RuntimeKindCodex
	records[id] = manager
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(&computerUseTestDriver{})
	})
	names := func() []string {
		t.Helper()
		client := taskMCPClient(t, h, id)
		result, err := client.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(result.Tools))
		for _, tool := range result.Tools {
			out = append(out, tool.Name)
		}
		return out
	}
	assertRegistered := func(want bool) {
		t.Helper()
		if got := slices.Contains(names(), computerUseToolName); got != want {
			t.Fatalf("computer_use registered = %t, want %t", got, want)
		}
	}

	// The desktop tool registers automatically once the server session exists.
	h.registerAppPlatformTools(id)
	assertRegistered(true)

	// A stored manual opt-out removes it from the Agent catalog.
	manager = records[id]
	manager.RuntimeOptions = map[string]any{agentruntime.ToolStatesOption: map[string]any{computerUseToolName: false}}
	records[id] = manager
	h.registerAppPlatformTools(id)
	assertRegistered(false)

	// Clearing the opt-out restores auto-registration.
	manager = records[id]
	manager.RuntimeOptions = nil
	records[id] = manager
	h.registerAppPlatformTools(id)
	assertRegistered(true)
}

func TestComputerUseToolControlRequiresSession(t *testing.T) {
	harness := func(t *testing.T) (*Handler, string, func(string, any, int) agentToolsResponse) {
		t.Helper()
		item := completeWorkerAgent("computer-use-control", "cu-control")
		item.Status, item.DesiredState = "stopped", "stopped"
		controller := mustNewSeededServiceWithOptions(t, []agent.Agent{item}, runtimewiring.WithCodexRuntime())
		t.Cleanup(func() { _ = controller.Close() })
		if _, err := controller.SetDesiredState(item.ID, agent.DesiredStateStopped, false); err != nil {
			t.Fatal(err)
		}
		h := &Handler{serverNoAuth: true, agentEngine: agentengine.New(controller), agentRuntime: controller, im: im.NewService()}
		h.configPath = t.TempDir() + "/config.toml"
		request := func(method string, payload any, status int) agentToolsResponse {
			t.Helper()
			var body []byte
			if payload != nil {
				body, _ = json.Marshal(payload)
			}
			r := newDesktopOperatorRequest(method, "/api/v1/agents/"+item.ID+"/tools", string(body))
			r.SetPathValue("id", item.ID)
			w := httptest.NewRecorder()
			h.handleAgentTools(w, r)
			if w.Code != status {
				t.Fatalf("%s status = %d, want %d: %s", method, w.Code, status, w.Body)
			}
			var result agentToolsResponse
			if status == http.StatusOK {
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
			}
			return result
		}
		return h, item.ID, request
	}
	state := func(response agentToolsResponse) (agentToolState, bool) {
		for _, tool := range response.Tools {
			if tool.ID == computerUseToolName {
				return tool, true
			}
		}
		return agentToolState{}, false
	}
	enableSession := func(h *Handler) {
		h.computerUseOnce.Do(func() {
			h.computerUseSession = computeruse.New(&computerUseTestDriver{})
		})
	}

	t.Run("without session", func(t *testing.T) {
		h, _, request := harness(t)
		// Without a desktop session there is nothing to toggle.
		initial := request(http.MethodGet, nil, http.StatusOK)
		if _, ok := state(initial); ok || initial.CanManageDesktopPermissions {
			t.Fatal("computer use control exposed without a desktop session")
		}
		request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "states": map[string]bool{computerUseToolName: false}}, http.StatusUnprocessableEntity)
		_ = h
	})

	t.Run("with session", func(t *testing.T) {
		h, agentID, request := harness(t)
		enableSession(h)
		// With a session the control appears enabled by default.
		withSession := request(http.MethodGet, nil, http.StatusOK)
		shown, ok := state(withSession)
		if !ok || shown.Group != agentruntime.PlatformTools || !shown.Enabled {
			t.Fatalf("computer use control = %+v, enabled platform control wanted", shown)
		}
		if withSession.CanManageDesktopPermissions != (runtime.GOOS == "darwin") {
			t.Fatalf("local saved app capability = %v on %s", withSession.CanManageDesktopPermissions, runtime.GOOS)
		}
		for _, tc := range []struct {
			name string
			edit func(*http.Request)
			want bool
		}{
			{"local", func(*http.Request) {}, runtime.GOOS == "darwin"},
			{"remote", func(r *http.Request) { r.RemoteAddr = "192.0.2.2:1234" }, false},
			{"forwarded", func(r *http.Request) { r.Header.Set("Forwarded", "for=192.0.2.2") }, false},
			{"cross-origin", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, false},
			{"agent", func(r *http.Request) { r.Header.Set("X-CSGClaw-Caller-Agent", agentID) }, false},
			{"invalid credential", func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") }, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				get := func(path string, handler http.HandlerFunc) *httptest.ResponseRecorder {
					r := newDesktopOperatorRequest(http.MethodGet, "/api/v1/agents/"+agentID+path, "")
					r.SetPathValue("id", agentID)
					tc.edit(r)
					w := httptest.NewRecorder()
					handler(w, r)
					return w
				}
				w := get("/tools", h.handleAgentTools)
				var snapshot agentToolsResponse
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &snapshot) != nil || snapshot.CanManageDesktopPermissions != tc.want {
					t.Fatalf("tools capability: %d %s", w.Code, w.Body)
				}
				w = get("/desktop-permissions", h.handleDesktopPermissions)
				if tc.want && w.Code != http.StatusOK || !tc.want && (w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "desktop_permissions_unavailable")) {
					t.Fatalf("permissions response: %d %s", w.Code, w.Body)
				}
			})
		}

		// The user can switch it off and on again; the state persists per Agent.
		offResponse := request(http.MethodPut, map[string]any{"resource_version": withSession.ResourceVersion, "states": map[string]bool{computerUseToolName: false}}, http.StatusOK)
		off, ok := state(offResponse)
		if !ok || off.Enabled || offResponse.CanManageDesktopPermissions != withSession.CanManageDesktopPermissions {
			t.Fatalf("computer use control after disable = %+v", off)
		}
		on, ok := state(request(http.MethodPut, map[string]any{"resource_version": offResponse.ResourceVersion, "states": map[string]bool{computerUseToolName: true}}, http.StatusOK))
		if !ok || !on.Enabled {
			t.Fatalf("computer use control after enable = %+v", on)
		}
	})
}

func TestComputerUseOperatorAuthorization(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = false
	h.serverAccessToken = "test-server-operator"
	h.computerUseOnce.Do(func() {
		h.computerUseSession = computeruse.New(&computerUseTestDriver{})
	})
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Operator scope", CreatorID: im.AdminUserID, MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	router := h.Routes()
	url := "/api/v1/rooms/" + room.ID + "/computer-use"
	send := func(method, body, authorization string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, url+"?frame=1", bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s authorization %q: got %d, want %d: %s", method, authorization, w.Code, status, w.Body.String())
		}
		return w
	}
	send(http.MethodGet, "", "", http.StatusForbidden)
	send(http.MethodGet, "", "Bearer invalid", http.StatusForbidden)
	send(http.MethodPost, `{"action":"share"}`, "Bearer test-server-operator", http.StatusOK)
	send(http.MethodGet, "", "Bearer test-server-operator", 400)
}

func assertDesktopCardStatus(t *testing.T, h *Handler, roomID, want string) {
	t.Helper()
	messages, err := h.im.ListMessages(roomID)
	if err != nil || len(messages) != 2 {
		t.Fatalf("expected original card, got %d messages: %v", len(messages), err)
	}
	meta := messages[1].Metadata["csgclaw"].(map[string]any)
	if got := meta["computer_use_request"].(map[string]any)["status"]; got != want {
		t.Fatalf("card status %v, want %s", got, want)
	}
}

func TestComputerUseManualShareRetiresApproval(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	session := computeruse.New(&computerUseTestDriver{})
	t.Cleanup(session.Close)
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Window approval", CreatorID: im.AdminUserID, MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	approval, _, err := h.requestComputerUseShare(room.ID, "agent-dev")
	if err != nil {
		t.Fatal(err)
	}
	router := h.Routes()
	send := func(body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := newDesktopOperatorRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/computer-use", body)
		if body == `{"action":"stop"}` {
			r.Header.Set(desktopShareHeader, h.computerUseSession.State(room.ID).ShareID)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", body, w.Code, status, w.Body)
		}
		return w
	}
	send(computerUseTestWindowShare, http.StatusOK)
	if _, err := h.waitForComputerUseShare(t.Context(), approval); err != nil {
		t.Fatal(err)
	}
	assertDesktopCardStatus(t, h, room.ID, "allowed")
	send(`{"action":"share"}`, http.StatusConflict)
	card := fmt.Sprintf(`{"action":"share","approval_id":%q}`, approval.ID)
	if w := send(card, http.StatusConflict); apiErrorCode(t, w.Body.String()) != "desktop_approval_invalid" {
		t.Fatalf("expected retired approval: %s", w.Body)
	}
	if state := session.State(room.ID); state.WindowID != 42 {
		t.Fatalf("window share was replaced: %+v", state)
	}
	send(`{"action":"stop"}`, http.StatusOK)
	send(card, http.StatusConflict)
}

func TestComputerUseApprovalRechecksAgentToolState(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	session := computeruse.New(driver)
	t.Cleanup(session.Close)
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Disabled during approval", CreatorID: im.AdminUserID, MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	const agentID = "agent-dev"
	registerDesktopFixture(h, room.ID, agentID)
	client := taskMCPClient(t, h, agentID)
	toolDone := make(chan error, 1)
	go func() {
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "computer_use",
			Arguments: map[string]any{"room_id": room.ID, "action": "screenshot"},
		})
		if err == nil {
			if !result.IsError || len(result.Content) == 0 {
				err = fmt.Errorf("disabled tool returned %+v", result)
			} else if failure, ok := result.Content[0].(*mcp.TextContent); !ok || !strings.Contains(failure.Text, "disabled") {
				err = fmt.Errorf("unexpected tool failure: %+v", result.Content)
			}
		}
		toolDone <- err
	}()
	requestID := waitForDesktopRequestID(t, h, room.ID)
	records := h.svc.(appTaskTestRecords).records
	current := records[agentID]
	current.RuntimeOptions = map[string]any{agentruntime.ToolStatesOption: map[string]any{computerUseToolName: false}}
	records[agentID] = current

	body := fmt.Sprintf(`{"action":"share","approval_id":%q}`, requestID)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, newDesktopOperatorRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/computer-use", body))
	if w.Code != http.StatusOK {
		t.Fatalf("share: got %d: %s", w.Code, w.Body)
	}
	select {
	case err := <-toolDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting tool did not return")
	}
	if len(driver.commands) != 1 {
		t.Fatalf("expected only the operator's share check: %+v", driver.commands)
	}
}

func TestComputerUseApprovalSurvivesOneWaiterCancellation(t *testing.T) {
	h := newAppTaskTestHandler(t)
	session := computeruse.New(&computerUseTestDriver{})
	t.Cleanup(session.Close)
	store := &h.computerUseApprovals
	first, _, _, err := store.openRequest(session, "room", "agent-dev", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	other, created, _, err := store.openRequest(session, "room", "agent-qa", time.Minute)
	if err != nil || !created || other.ID == first.ID {
		t.Fatal("different agents joined one approval")
	}
	second, created, _, err := store.openRequest(session, "room", "agent-dev", time.Minute)
	if err != nil || created || second.computerUseApproval != first.computerUseApproval {
		t.Fatalf("expected a shared approval: %+v, created=%t, err=%v", second, created, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.waitForComputerUseShare(ctx, first); !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller: %v", err)
	}
	if status, _, _ := store.decision(second.ID); status != computerUseApprovalPending {
		t.Fatalf("other caller lost its approval: %v", status)
	}
	if _, err := h.waitForComputerUseShare(ctx, second); !errors.Is(err, context.Canceled) {
		t.Fatalf("last caller: %v", err)
	}
	if err := store.share(t.Context(), session, "room", 0, second.ID, "", nil); !errors.Is(err, errComputerUseApprovalUnknown) {
		t.Fatalf("approval should expire after the last caller leaves: %v", err)
	}
}

func TestComputerUseCanRetryApprovalAfterShareFailure(t *testing.T) {
	store := &computerUseApprovalStore{}
	session := computeruse.New(&computerUseTestDriver{})
	t.Cleanup(session.Close)
	ctx := t.Context()
	if err := session.Share(ctx, "other-room", 0); err != nil {
		t.Fatal(err)
	}
	request, _, _, err := store.openRequest(session, "room", "agent-dev", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.share(ctx, session, "room", 0, request.ID, "", nil); !errors.Is(err, computeruse.ErrBusy) {
		t.Fatalf("expected busy desktop: %v", err)
	}
	if status, _, _ := store.decision(request.ID); status != computerUseApprovalPending {
		t.Fatalf("failed share consumed the approval: %v", status)
	}
	if err := session.Stop("other-room", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.share(ctx, session, "room", 0, request.ID, "", nil); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if err := store.share(ctx, session, "room", 0, request.ID, "", nil); !errors.Is(err, errComputerUseApprovalUnknown) {
		t.Fatalf("successful approval was reusable: %v", err)
	}
}

func TestComputerUseApprovalBindsExactShare(t *testing.T) {
	for _, mode := range []string{"card", "toolbar"} {
		t.Run(mode, func(t *testing.T) {
			h := &Handler{}
			driver := &computerUseTestDriver{}
			session := computeruse.New(driver)
			t.Cleanup(session.Close)
			ctx := t.Context()
			store := &h.computerUseApprovals
			approval, _, _, err := store.openRequest(session, "room", "agent-dev", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			id := approval.ID
			if mode == "toolbar" {
				id = ""
			}
			if err := store.share(ctx, session, "room", 0, id, "", nil); err != nil {
				t.Fatal(err)
			}
			original := session.State("room").ShareID
			if err := session.Stop("room", original); err != nil {
				t.Fatal(err)
			}
			if err := store.share(ctx, session, "room", 0, "", "", nil); err != nil {
				t.Fatal(err)
			}
			replacement := session.State("room").ShareID
			got, err := h.waitForComputerUseShare(ctx, approval)
			if err != nil || got == "" || got != original || got == replacement {
				t.Fatalf("approval resolved to %q, want original %q, replacement %q, err: %v", got, original, replacement, err)
			}
			before := len(driver.commands)
			if _, err := session.Execute(ctx, "room", "agent-dev", computeruse.Command{
				Action: "screenshot", ExpectedShare: got,
			}); !errors.Is(err, computeruse.ErrShareChanged) {
				t.Fatalf("old request could access replacement share: %v", err)
			}
			if len(driver.commands) != before {
				t.Fatal("old screenshot reached the driver")
			}
			if record, created, shareID, err := store.openRequest(session, "room", "agent-dev", time.Minute); record != nil ||
				created || shareID != replacement || err != nil {
				t.Fatalf("an existing share should bypass approval: record=%v, created=%t, share=%q, err=%v", record, created, shareID, err)
			}
		})
	}
}

func TestComputerUseInvalidCommandsDoNotRequestApproval(t *testing.T) {
	h := newAppTaskTestHandler(t)
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "5ms")
	driver := &computerUseTestDriver{}
	session := computeruse.New(driver)
	t.Cleanup(session.Close)
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Invalid desktop command", CreatorID: im.AdminUserID, MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	before, err := h.im.ListMessages(room.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args      map[string]any
		errorText string
	}{
		{map[string]any{"action": "activate_window"}, "window_id is required"},
		{map[string]any{"action": "drag", "x": -1, "frame_revision": 1}, "invalid desktop command"},
		{map[string]any{"action": "click", "x": 10, "y": 10}, "desktop frame is stale"},
		{map[string]any{"action": "click", "x": 10, "y": 10, "frame_revision": 1}, "desktop frame is stale"},
	} {
		tc.args["room_id"] = room.ID
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "computer_use", Arguments: tc.args})
		if err != nil || result == nil || !result.IsError || len(result.Content) == 0 {
			t.Fatalf("invalid command %+v returned %+v, %v", tc.args, result, err)
		}
		if failure, ok := result.Content[0].(*mcp.TextContent); !ok || !strings.Contains(failure.Text, tc.errorText) {
			t.Fatalf("invalid command %+v: got %+v, want %q", tc.args, result.Content, tc.errorText)
		}
	}
	after, err := h.im.ListMessages(room.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) || len(driver.commands) != 0 || session.State(room.ID).Shared {
		t.Fatal("an invalid command requested approval or accessed the desktop")
	}
}

type computerUseDelayedBody struct {
	io.Reader
	reading chan struct{}
}

func (b *computerUseDelayedBody) Read(p []byte) (int, error) {
	select {
	case b.reading <- struct{}{}:
	default:
	}
	return b.Reader.Read(p)
}

func TestComputerUseRoomDeletionRejectsShareThatPassedInitialAuthorization(t *testing.T) {
	for _, mode := range []string{"toolbar", "card"} {
		t.Run(mode, func(t *testing.T) {
			h := newAppTaskTestHandler(t)
			h.serverNoAuth = true
			driver := &computerUseTestDriver{}
			session := computeruse.New(driver)
			t.Cleanup(session.Close)
			h.computerUseOnce.Do(func() { h.computerUseSession = session })
			room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Delete during desktop share", CreatorID: im.AdminUserID, MemberIDs: []string{"dev"}})
			if err != nil {
				t.Fatal(err)
			}
			body := `{"action":"share"}`
			var approval *computerUseWaiter
			if mode == "card" {
				approval, _, err = h.requestComputerUseShare(room.ID, "agent-dev")
				if err != nil {
					t.Fatal(err)
				}
				body = fmt.Sprintf(`{"action":"share","approval_id":%q}`, approval.ID)
			}

			reader, writer := io.Pipe()
			defer writer.Close()
			defer reader.Close()
			reading := make(chan struct{}, 1)
			roomURL := "/api/v1/rooms/" + room.ID
			req := newDesktopOperatorRequest(http.MethodPost, roomURL+"/computer-use", "")
			req.Body = io.NopCloser(&computerUseDelayedBody{Reader: reader, reading: reading})
			router := h.Routes()
			response := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				response <- rec
			}()
			select {
			case <-reading:
			case <-time.After(5 * time.Second):
				t.Fatal("share request did not reach body decoding")
			}

			deleted := httptest.NewRecorder()
			router.ServeHTTP(deleted, httptest.NewRequest(http.MethodDelete, roomURL, nil))
			if deleted.Code != http.StatusNoContent {
				t.Fatalf("room delete: %d %s", deleted.Code, deleted.Body)
			}
			if _, err := io.WriteString(writer, body); err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
			select {
			case rec := <-response:
				if rec.Code != http.StatusForbidden {
					t.Fatalf("share after delete: %d %s", rec.Code, rec.Body)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("share request did not finish")
			}
			if approval != nil {
				if status, _, _ := h.computerUseApprovals.decision(approval.ID); status != computerUseApprovalAbandoned {
					t.Fatalf("deleted room left an active approval: %v", status)
				}
			}
			if session.State(room.ID).Shared || len(driver.commands) != 0 {
				t.Fatal("deleted room could start a desktop share")
			}
		})
	}
}

type computerUseBlockingScreenshot struct {
	entered chan struct{}
	resume  chan struct{}
}

func (d computerUseBlockingScreenshot) Execute(ctx context.Context, cmd computeruse.Command) ([]byte, error) {
	if cmd.ExpectedShare == "" {
		return []byte("desktop frame"), nil
	}
	select {
	case d.entered <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-d.resume:
		return []byte("desktop frame"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestComputerUseDeletingUnrelatedRoomDoesNotStartHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h := &Handler{}
	driver := computerUseBlockingScreenshot{entered: make(chan struct{}, 1), resume: make(chan struct{})}
	session := computeruse.New(driver)
	t.Cleanup(session.Close)
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	if err := session.Share(ctx, "active", 0); err != nil {
		t.Fatal(err)
	}
	shareID := session.State("active").ShareID
	first := make(chan error, 1)
	go func() {
		_, err := session.Execute(ctx, "active", "agent", computeruse.Command{
			Action: "screenshot", ExpectedShare: shareID,
		})
		first <- err
	}()
	select {
	case <-driver.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	removed := make(chan struct{})
	deleted := make(chan error, 1)
	go func() {
		deleted <- h.deleteComputerUseRoom("unrelated", func() error {
			close(removed)
			return nil
		})
	}()
	<-removed

	next := make(chan error, 1)
	go func() {
		_, err := session.Execute(ctx, "active", "agent", computeruse.Command{
			Action: "screenshot", ExpectedShare: shareID,
		})
		next <- err
	}()
	// Keep the first operation in flight while the deletion and next request
	// reach the desktop. Neither should interrupt the active room's work.
	select {
	case err := <-next:
		t.Fatalf("queued request finished during unrelated room deletion: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(driver.resume)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if err := <-next; err != nil {
		t.Fatalf("unrelated room caused a handoff: %v", err)
	}
	if state := session.State("active"); state.ShareID != shareID {
		t.Fatalf("unrelated room deletion affected the share: %+v", state)
	}
}

func TestComputerUsePermissionHelp(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	h.computerUseOnce.Do(func() { h.computerUseSession = computeruse.New(driver) })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	router := h.Routes()
	send := func(action, peer, forwarded string) *httptest.ResponseRecorder {
		r := newDesktopOperatorRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/computer-use", `{"action":"`+action+`"}`)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-For", forwarded)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		peer, forwarded string
		local           bool
	}{
		{"127.0.0.1:1234", "", runtime.GOOS == "darwin"},
		{"192.0.2.2:1234", "", false},
		{"127.0.0.1:1234", "192.0.2.2", false},
	} {
		w := send("permission_help", tc.peer, tc.forwarded)
		var help struct {
			CanOpen bool   `json:"can_open"`
			Host    string `json:"host"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &help) != nil || help.CanOpen != tc.local || (tc.local && help.Host != "iTerm2") || (!tc.local && help.Host != "") {
			t.Fatalf("bad permission guidance: %d %s", w.Code, w.Body)
		}
		if !tc.local {
			for _, action := range []string{"open_screen_settings", "open_input_settings"} {
				if w := send(action, tc.peer, tc.forwarded); w.Code != 403 {
					t.Fatalf("unexpected settings access: %d", w.Code)
				}
			}
		}
	}
	if desktopSettingsURL("https://example.org") != "" || !strings.HasSuffix(desktopSettingsURL("open_screen_settings"), "?Privacy_ScreenCapture") || !strings.HasSuffix(desktopSettingsURL("open_input_settings"), "?Privacy_Accessibility") {
		t.Fatal("unexpected settings target")
	}
	if len(driver.commands) != 0 || h.computerUse().State(room.ID).Shared {
		t.Fatal("permission guidance must not access or share the desktop")
	}
}

func TestComputerUseWindowApprovalNarrowsWaitingScreenshot(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	driver := &computerUseTestDriver{}
	session := computeruse.New(driver)
	t.Cleanup(session.Close)
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Window approval", CreatorID: im.AdminUserID, MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan *mcp.CallToolResult, 1)
	go func() {
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "computer_use", Arguments: map[string]any{"room_id": room.ID, "action": "screenshot"}})
		if err != nil {
			done <- nil
			return
		}
		done <- result
	}()
	id := waitForDesktopRequestID(t, h, room.ID)
	body := strings.TrimSuffix(computerUseTestWindowShare, "}") + fmt.Sprintf(`,"approval_id":%q}`, id)
	req := newDesktopOperatorRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/computer-use", body)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("approve window: %d %s", w.Code, w.Body)
	}
	result := <-done
	if result == nil || result.IsError {
		t.Fatal("waiting screenshot failed")
	}
	screenshotRevision(t, result, 42)
	for _, cmd := range driver.commands {
		if cmd.Action == "screenshot" && cmd.WindowID != 42 {
			t.Fatal("captured outside the approved window")
		}
	}
}

func TestDesktopShareBoundToWork(t *testing.T) {
	h := newAppTaskTestHandler(t)
	session := computeruse.New(&computerUseTestDriver{})
	defer session.Close()
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	participant := h.agentPlatformParticipant("agent-dev")
	work := &scopeTestWork{work: map[string][]apitypes.ParticipantWorkUpdate{participant: {{RoomID: "room", LeaseID: "first"}, {RoomID: "other", LeaseID: "unrelated"}}}}
	h.participantWork = work
	store := &h.computerUseApprovals
	request := func() (*computerUseWaiter, error) {
		rec, _, _, err := store.openTurnRequest(session, "room", "agent-dev", time.Minute, h.desktopTurn("room", "agent-dev"))
		return rec, err
	}
	approve := func() string {
		t.Helper()
		rec, err := request()
		if err != nil || rec == nil || rec.turn == nil {
			t.Fatalf("missing turn: %v", err)
		}
		if err := store.share(t.Context(), session, "room", 0, rec.ID, "", nil); err != nil {
			t.Fatal(err)
		}
		return session.State("room").ShareID
	}
	id := approve()
	if err := store.stop(session, "room", id); err != nil {
		t.Fatal(err)
	}
	if _, err := request(); !errors.Is(err, errDesktopStopped) {
		t.Fatalf("stopped turn requested approval: %v", err)
	}
	work.work[participant][0].LeaseID = "second"
	approve()
	work.work[participant][0].StopState = apitypes.ParticipantWorkStopStateRequested
	if session.State("room").Shared {
		t.Fatal("stop did not revoke sharing")
	}
	work.work[participant][0] = apitypes.ParticipantWorkUpdate{RoomID: "room", LeaseID: "third"}
	approve()
	work.work[participant][0].LeaseID = "fourth"
	if session.State("room").Shared {
		t.Fatal("next turn inherited sharing")
	}
}

func TestDesktopStopWithoutWorkNeedsFreshManualShare(t *testing.T) {
	session := computeruse.New(&computerUseTestDriver{})
	defer session.Close()
	var store computerUseApprovalStore
	share := func() {
		t.Helper()
		if err := store.share(t.Context(), session, "room", 0, "", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	share()
	id := session.State("room").ShareID
	if err := store.stop(session, "room", id); err != nil {
		t.Fatal(err)
	}
	if record, _, _, err := store.openRequest(session, "room", "agent", time.Minute); record != nil || !errors.Is(err, errDesktopStopped) {
		t.Fatal("stopped room prompted again")
	}
	share()
	if err := store.stop(session, "room", id); !errors.Is(err, computeruse.ErrShareChanged) || !session.State("room").Shared {
		t.Fatal("old stop affected the new share")
	}
}

func TestDesktopAmbiguousWorkDoesNotChooseAThread(t *testing.T) {
	h := newAppTaskTestHandler(t)
	participant := h.agentPlatformParticipant("agent-dev")
	h.participantWork = &scopeTestWork{work: map[string][]apitypes.ParticipantWorkUpdate{participant: {{RoomID: "room", LeaseID: "one"}, {RoomID: "room", LeaseID: "two"}}}}
	if h.desktopTurn("room", "agent-dev") != nil {
		t.Fatal("inferred a lease from ambiguous turns")
	}
}

func TestDesktopConcurrentApprovalLifetime(t *testing.T) {
	for _, mode := range []string{"ended before approval", "ended after approval", "canceled waiter"} {
		t.Run(mode, func(t *testing.T) {
			h := new(Handler)
			s := &h.computerUseApprovals
			session := computeruse.New(&computerUseTestDriver{})
			defer session.Close()
			var aDone, bDone atomic.Bool
			request := func(lease string, done *atomic.Bool) *computerUseWaiter {
				turn := &desktopLease{desktopTurnKey{"room", "a", lease}, func() bool { return !done.Load() }}
				w, _, _, err := s.openTurnRequest(session, "room", "a", time.Minute, turn)
				if err != nil {
					t.Fatal(err)
				}
				return w
			}
			a, b := request("a", &aDone), request("b", &bDone)
			if a.ID != b.ID {
				t.Fatal("expected one approval")
			}
			switch mode {
			case "ended before approval":
				aDone.Store(true)
			case "canceled waiter":
				h.releaseComputerUseWaiter(a, true)
			}
			if err := s.share(t.Context(), session, "room", 0, b.ID, "", nil); err != nil {
				t.Fatal(err)
			}
			if mode != "canceled waiter" {
				aDone.Store(true)
				if _, err := h.waitForComputerUseShare(t.Context(), a); err == nil {
					t.Fatal("ended turn received share")
				}
			}
			if id, err := h.waitForComputerUseShare(t.Context(), b); err != nil || id == "" || id != session.State("room").ShareID {
				t.Fatalf("remaining waiter lost share: %v", err)
			}
			bDone.Store(true)
			if session.State("room").Shared {
				t.Fatal("share outlived remaining waiter")
			}
		})
	}
}

func TestDesktopApprovalBeforeDeadline(t *testing.T) {
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "100ms")
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{}
		store := &h.computerUseApprovals
		session := computeruse.New(&computerUseTestDriver{})
		defer session.Close()
		w, _, _, err := store.openRequest(session, "room", "a", 100*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			time.Sleep(99 * time.Millisecond)
			if err := store.share(t.Context(), session, "room", 0, w.ID, "", nil); err != nil {
				t.Error(err)
			}
		}()
		id, err := h.waitForComputerUseShare(t.Context(), w)
		if err != nil || id == "" || id != session.State("room").ShareID {
			t.Fatalf("approval lost at deadline: %q, %v", id, err)
		}
	})
}

func TestDesktopApprovalTimingFitsRuntime(t *testing.T) {
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "")
	dsh := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: make(http.Header)}}
	dsh.Extra.Header.Set(runtimedsh.AppMCPSessionHeader, "dsh-fixture")
	if got := computerUseApprovalTiming(nil); got.wait != 2*time.Minute || got.extension != time.Minute {
		t.Fatalf("default timing: %+v", got)
	}
	if got := computerUseApprovalTiming(dsh); got.wait != 45*time.Second || got.extension != 10*time.Second {
		t.Fatalf("DSH timing: %+v", got)
	}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "20s")
	if got := computerUseApprovalTiming(dsh); got.wait != 20*time.Second {
		t.Fatalf("DSH timing ignored lower configured wait: %+v", got)
	}
}

func TestDesktopApprovalExtensionKeepsWaitersAndScope(t *testing.T) {
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "30s")
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Other", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		driver := &computerUseTestDriver{}
		session := computeruse.New(driver)
		defer session.Close()
		h.computerUseOnce.Do(func() { h.computerUseSession = session })
		const agent = "agent-dev"
		start := time.Now()
		a, _, err := h.requestComputerUseShare(room.ID, agent)
		if err != nil {
			t.Fatal(err)
		}
		router := h.Routes()
		post := func(roomID, action, caller string) *httptest.ResponseRecorder {
			req := newDesktopOperatorRequest(http.MethodPost, "/api/v1/rooms/"+roomID+"/computer-use",
				fmt.Sprintf(`{"action":%q,"approval_id":%q}`, action, a.ID))
			req.Header.Set("X-CSGClaw-Caller-Agent", caller)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			return w
		}
		if w := post(room.ID, "extend_approval", agent); w.Code != http.StatusForbidden {
			t.Fatalf("agent could extend the card: %d %s", w.Code, w.Body)
		}
		if w := post(other.ID, "extend_approval", ""); w.Code != http.StatusConflict {
			t.Fatalf("other room could extend the card: %d %s", w.Code, w.Body)
		}
		waiting := make(chan error, 1)
		go func() {
			_, err := h.waitForComputerUseShare(t.Context(), a)
			waiting <- err
		}()
		time.Sleep(20 * time.Second)
		b, _, err := h.requestComputerUseShare(room.ID, agent)
		if err != nil || b.ID != a.ID {
			t.Fatalf("second waiter did not reuse the card: %v", err)
		}
		_, _, original := h.computerUseApprovals.decision(a.ID)
		if !original.Equal(start.Add(30 * time.Second)) {
			t.Fatalf("joining waiter moved original deadline: %s", original)
		}
		want := original.Add(time.Minute).UnixMilli()
		for range 2 {
			w := post(room.ID, "extend_approval", "")
			var reply map[string]int64
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply["expires_at"] != want {
				t.Fatalf("extension: %d %s", w.Code, w.Body)
			}
		}
		messages, err := h.im.ListMessages(room.ID)
		if err != nil || len(messages) != 2 {
			t.Fatalf("extension did not update the existing card: %d messages, %v", len(messages), err)
		}
		meta := messages[1].Metadata["csgclaw"].(map[string]any)["computer_use_request"].(map[string]any)
		if meta["status"] != "pending" || meta["extended"] != true || fmt.Sprint(meta["expires_at"]) != fmt.Sprint(want) {
			t.Fatalf("extension metadata: %+v", meta)
		}
		time.Sleep(20 * time.Second)
		select {
		case err := <-waiting:
			t.Fatalf("waiter returned at original deadline: %v", err)
		default:
		}
		if session.State(room.ID).Shared || len(driver.commands) != 0 {
			t.Fatal("extending a request must not invoke the desktop driver or start a share")
		}
		if w := post(room.ID, "share", ""); w.Code != http.StatusOK {
			t.Fatalf("share after original deadline: %d %s", w.Code, w.Body)
		}
		if _, err := h.waitForComputerUseShare(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		if err := <-waiting; err != nil {
			t.Fatal(err)
		}
		if w := post(room.ID, "extend_approval", ""); w.Code != http.StatusConflict {
			t.Fatalf("answered card accepted extension: %d %s", w.Code, w.Body)
		}
	})
}

func TestDesktopApprovalTimeoutBlocksOnlyWaitingTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{}
		store := &h.computerUseApprovals
		session := computeruse.New(&computerUseTestDriver{})
		defer session.Close()
		turn := &desktopLease{desktopTurnKey{"room", "agent", "first"}, func() bool { return true }}
		waiter, _, _, err := store.openTurnRequest(session, "room", "agent", time.Minute, turn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.waitForComputerUseShare(t.Context(), waiter); !errors.Is(err, errDesktopApprovalTimedOut) {
			t.Fatalf("first wait: %v", err)
		}
		if _, _, _, err := store.openTurnRequest(session, "room", "agent", time.Minute, turn); !errors.Is(err, errDesktopApprovalTimedOut) {
			t.Fatalf("same turn could open another card: %v", err)
		}
		next := &desktopLease{desktopTurnKey{"room", "agent", "second"}, func() bool { return true }}
		fresh, created, share, err := store.openTurnRequest(session, "room", "agent", time.Minute, next)
		if err != nil || !created || share != "" || fresh.ID == waiter.ID {
			t.Fatalf("new turn did not receive a fresh request: %v", err)
		}
	})
}

func TestDesktopStopIsScopedToLease(t *testing.T) {
	var s computerUseApprovalStore
	session := computeruse.New(&computerUseTestDriver{})
	defer session.Close()
	request := func(agent, lease string) (*computerUseWaiter, error) {
		turn := &desktopLease{desktopTurnKey{"room", agent, lease}, func() bool { return true }}
		w, _, _, err := s.openTurnRequest(session, "room", agent, time.Minute, turn)
		return w, err
	}
	a, err := request("a", "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.share(t.Context(), session, "room", 0, a.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.stop(session, "room", session.State("room").ShareID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.openRequest(session, "room", "a", time.Minute); !errors.Is(err, errDesktopStopped) {
		t.Fatalf("ambiguous turn after stop: %v", err)
	}
	if _, _, _, err := s.openRequest(session, "room", "b", time.Minute); err != nil {
		t.Fatalf("unrelated agent blocked: %v", err)
	}
	if _, err := request("b", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := request("a", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := request("a", "1"); !errors.Is(err, errDesktopStopped) {
		t.Fatal("stopped turn joined another approval")
	}
}

func TestDesktopManualShareDiscardsStaleApproval(t *testing.T) {
	var s computerUseApprovalStore
	session := computeruse.New(&computerUseTestDriver{})
	defer session.Close()
	active := true
	turn := &desktopLease{desktopTurnKey{"room", "a", "1"}, func() bool { return active }}
	w, _, _, err := s.openTurnRequest(session, "room", "a", time.Minute, turn)
	if err != nil {
		t.Fatal(err)
	}
	active = false
	if err := s.share(t.Context(), session, "room", 0, "", "", nil); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := s.decision(w.ID); status != computerUseApprovalAbandoned || !session.State("room").Shared {
		t.Fatal("manual share consumed stale card or failed to start")
	}
}

func TestDesktopMixedStop(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("lateBinding=%t", late), func(t *testing.T) {
			var s computerUseApprovalStore
			session := computeruse.New(&computerUseTestDriver{})
			defer session.Close()
			w, _, _, err := s.openRequest(session, "room", "a", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			turn := &desktopLease{desktopTurnKey{"room", "a", "1"}, func() bool { return true }}
			if !late {
				joined, _, _, err := s.openTurnRequest(session, "room", "a", time.Minute, turn)
				if err != nil || joined.ID != w.ID {
					t.Fatalf("join: %v", err)
				}
			}
			if err := s.share(t.Context(), session, "room", 0, w.ID, "", nil); err != nil {
				t.Fatal(err)
			}
			id := session.State("room").ShareID
			if late {
				s.mu.Lock()
				err = s.bindLocked(session, "room", id, turn)
				s.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.stop(session, "room", id); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := s.openRequest(session, "room", "a", time.Minute); !errors.Is(err, errDesktopStopped) {
				t.Fatalf("unidentified request after stop: %v", err)
			}
			if _, _, _, err := s.openTurnRequest(session, "room", "a", time.Minute, turn); !errors.Is(err, errDesktopStopped) {
				t.Fatalf("bound turn after stop: %v", err)
			}
			other := &desktopLease{desktopTurnKey{"room", "b", "2"}, func() bool { return true }}
			if _, created, _, err := s.openTurnRequest(session, "room", "b", time.Minute, other); err != nil || !created {
				t.Fatalf("unrelated turn blocked: %v", err)
			}
		})
	}
}

func TestComputerUseRequiresBoundRoom(t *testing.T) {
	h := newAppTaskTestHandler(t)
	args := map[string]any{"room_id": "supplied"}
	for _, conversation := range []string{"", "feishu:room:foreign", "csgclaw-im:binding", "csgclaw-im:binding:room:", "csgclaw-im::room:other"} {
		if err := h.scopeAppPlatformRoomConversation("agent-dev", computerUseToolName, conversation, "", args); err == nil {
			t.Fatalf("accepted %q", conversation)
		}
	}
	if err := h.scopeAppPlatformRoomConversation("agent-dev", computerUseToolName, "csgclaw-im:binding:room:bound:thread:thread", "", args); err != nil || args["room_id"] != "bound" {
		t.Fatalf("binding: %v %v", args, err)
	}
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}
	if err := h.scopeAppPlatformRoomTool("agent-dev", computerUseToolName, req, args); err == nil {
		t.Fatal("accepted unbound MCP request")
	}
}

type pendingDesktopDriver struct{ entered, release chan struct{} }

func (d pendingDesktopDriver) Execute(ctx context.Context, c computeruse.Command) ([]byte, error) {
	close(d.entered)
	select {
	case <-d.release:
		return []byte("frame"), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func TestDesktopPendingGrantDoesNotBlockDenial(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	d := pendingDesktopDriver{make(chan struct{}), make(chan struct{})}
	session := computeruse.New(d)
	defer session.Close()
	defer cancel()
	var s computerUseApprovalStore
	a, _, _, err := s.openRequest(session, "a", "agent", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.share(ctx, session, "a", 0, a.ID, "", nil) }()
	select {
	case <-d.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	b, _, _, err := s.openRequest(session, "b", "agent", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.deny(b.ID, "b"); err != nil {
		t.Fatal(err)
	}
	if err = s.deny(a.ID, "a"); err != nil {
		t.Fatal(err)
	}
	close(d.release)
	if err = <-done; !errors.Is(err, errComputerUseApprovalUnknown) || session.State("a").Shared {
		t.Fatalf("invalidated approval survived: %v", err)
	}
}

func TestDesktopAppRequestRejectsFullShare(t *testing.T) {
	h := newAppTaskTestHandler(t)
	d := &computerUseTestDriver{}
	session := computeruse.New(d)
	defer session.Close()
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "App", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	w, _, err := h.requestDesktop(t.Context(), room.ID, "agent-dev", true, "Editor", "", computerUseApprovalTiming(nil))
	if err != nil {
		t.Fatal(err)
	}
	messages, err := h.im.ListMessages(room.ID)
	if err != nil || len(messages) == 0 || !strings.Contains(messages[len(messages)-1].Content, "Editor") {
		t.Fatalf("missing application: %v", err)
	}
	if err = h.computerUseApprovals.share(t.Context(), session, room.ID, 0, w.ID, "", nil); !errors.Is(err, computeruse.ErrScope) || len(d.commands) > 0 || session.State(room.ID).Shared {
		t.Fatalf("broadened app request: %v", err)
	}
	if _, _, err = h.requestDesktop(t.Context(), room.ID, "agent-dev", false, "", "", computerUseApprovalTiming(nil)); !errors.Is(err, computeruse.ErrBusy) {
		t.Fatalf("merged different scopes: %v", err)
	}
}
