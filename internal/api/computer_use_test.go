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
	"strconv"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/app/runtimewiring"
	"csgclaw/internal/computeruse"
	"csgclaw/internal/im"
	agentruntime "csgclaw/internal/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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
}

const computerUseTestSelection = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const computerUseTestWindowShare = `{"action":"share","window_id":42,"window_selection":"` + computerUseTestSelection + `"}`

func (d *computerUseTestDriver) Execute(_ context.Context, cmd computeruse.Command) ([]byte, error) {
	d.commands = append(d.commands, cmd)
	if cmd.Action == "list_windows" {
		return []byte(`[{"id":42,"title":"Test window","selection":"` + computerUseTestSelection + `"}]`), nil
	}
	if cmd.Action == "bind_window" && d.replacedWindow {
		return nil, computeruse.ErrWindowGone
	}
	if cmd.Action == "screenshot" {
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

func TestComputerUseRoomTakeover(t *testing.T) {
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
	send := func(method, suffix, body, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := newDesktopOperatorRequest(method, path+suffix, body)
		r.Header.Set(desktopControlHeader, token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, suffix, w.Code, status, w.Body.String())
		}
		return w
	}

	h.registerComputerUseTools("agent-dev")
	h.registerComputerUseTools("agent-outsider")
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

	send(http.MethodGet, "?frame=1", "", "", 200)
	frame := send(http.MethodGet, "?frame=1", "", "", 200)
	if frame.Header().Get("Content-Type") != "image/png" {
		t.Fatal("expected PNG frame")
	}

	response := send(http.MethodPost, "", `{"action":"takeover"}`, "", 200)
	var lease struct{ Token string }
	if err := json.Unmarshal(response.Body.Bytes(), &lease); err != nil || lease.Token == "" {
		t.Fatal("takeover did not grant a control token")
	}
	renew := newDesktopOperatorRequest(http.MethodPost, path, `{"action":"renew_control"}`)
	renew.Header.Set(desktopControlHeader, lease.Token)
	renew.Header.Set(desktopShareHeader, h.computerUseSession.State(room.ID).ShareID)
	beforeRenew := len(driver.commands)
	renewed := httptest.NewRecorder()
	router.ServeHTTP(renewed, renew)
	if renewed.Code != http.StatusNoContent || len(driver.commands) != beforeRenew {
		t.Fatalf("control renewal should succeed without calling the driver: %d %s", renewed.Code, renewed.Body)
	}
	args["action"] = "click"
	args["frame_revision"] = result.StructuredContent.(map[string]any)["frame_revision"]
	denyTaskTool(t, client, "computer_use", args)
	send(http.MethodPost, "", `{"action":"click","x":20,"y":40}`, "", 409)
	send(http.MethodPost, "", `{"action":"click","x":20,"y":40}`, lease.Token, 409)
	controlledFrame := send(http.MethodGet, "?frame=1", "", lease.Token, 200)
	revision, err := strconv.ParseUint(controlledFrame.Header().Get(desktopFrameHeader), 10, 64)
	if err != nil || revision == 0 {
		t.Fatal("controller must receive a frame revision")
	}
	click := fmt.Sprintf(`{"action":"click","x":20,"y":40,"frame_revision":%d}`, revision)
	send(http.MethodPost, "", click, lease.Token, 200)
	send(http.MethodPost, "", click, lease.Token, 409)
	if cmd := driver.commands[len(driver.commands)-1]; cmd.Action != "click" || cmd.X != 20 || cmd.Y != 40 {
		t.Fatalf("unexpected input: %+v", cmd)
	}
	send(http.MethodPost, "", `{"action":"release"}`, lease.Token, 200)
	denyTaskTool(t, client, "computer_use", args)
	observation, err := client.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "computer_use", Arguments: map[string]any{"room_id": room.ID, "action": "screenshot"},
	})
	if err != nil || observation.IsError {
		t.Fatalf("fresh screenshot: result=%+v err=%v", observation, err)
	}
	denyTaskTool(t, client, "computer_use", args)
	args["frame_revision"] = observation.StructuredContent.(map[string]any)["frame_revision"]
	callTaskTool(t, client, "computer_use", args, nil)
	send(http.MethodPost, "", `{"action":"stop"}`, "", 200)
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
	h.registerComputerUseTools("agent-dev")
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
	// Answering the card frees the room to ask again on the next tool call.
	if err := h.computerUseApprovals.deny(first.ID, room.ID); err != nil {
		t.Fatal(err)
	}
	third, _, err := h.requestComputerUseShare(room.ID, "agent-dev")
	if err != nil {
		t.Fatal(err)
	}
	if third.ID == first.ID {
		t.Fatal("an answered desktop request must not be reused")
	}
	if messages, err = h.im.ListMessages(room.ID); err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 {
		t.Fatalf("desktop approval card count after answering = %d, want 3", len(messages))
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
	h.registerComputerUseTools("agent-dev")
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
	h.registerComputerUseTools("agent-dev")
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
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("got %d, want %d: %s", w.Code, status, w.Body.String())
		}
		return w
	}
	h.registerComputerUseTools("agent-dev")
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
	frame := send(http.MethodGet, "?frame=1", "", 200)
	if frame.Body.String() != "test screenshot" || driver.commands[len(driver.commands)-1].WindowID != 42 {
		t.Fatal("operator preview must contain only the shared window PNG")
	}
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
	args["frame_revision"] = result.StructuredContent.(map[string]any)["frame_revision"]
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
		h := &Handler{serverNoAuth: true, agentEngine: agentengine.New(controller), agentRuntime: controller}
		request := func(method string, payload any, status int) agentToolsResponse {
			t.Helper()
			var body []byte
			if payload != nil {
				body, _ = json.Marshal(payload)
			}
			r := httptest.NewRequest(method, "/api/v1/agents/"+item.ID+"/tools", bytes.NewReader(body))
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
		if _, ok := state(initial); ok {
			t.Fatal("computer use control exposed without a desktop session")
		}
		request(http.MethodPut, map[string]any{"resource_version": initial.ResourceVersion, "states": map[string]bool{computerUseToolName: false}}, http.StatusUnprocessableEntity)
		_ = h
	})

	t.Run("with session", func(t *testing.T) {
		h, _, request := harness(t)
		enableSession(h)
		// With a session the control appears enabled by default.
		withSession := request(http.MethodGet, nil, http.StatusOK)
		shown, ok := state(withSession)
		if !ok || shown.Group != agentruntime.PlatformTools || !shown.Enabled {
			t.Fatalf("computer use control = %+v, enabled platform control wanted", shown)
		}

		// The user can switch it off and on again; the state persists per Agent.
		offResponse := request(http.MethodPut, map[string]any{"resource_version": withSession.ResourceVersion, "states": map[string]bool{computerUseToolName: false}}, http.StatusOK)
		off, ok := state(offResponse)
		if !ok || off.Enabled {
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
	if frame := send(http.MethodGet, "", "Bearer test-server-operator", http.StatusOK); frame.Header().Get("Content-Type") != "image/png" {
		t.Fatal("operator frame expected")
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
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", body, w.Code, status, w.Body)
		}
		return w
	}
	send(computerUseTestWindowShare, http.StatusOK)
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
	h.registerComputerUseTools(agentID)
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
	second, created, _, err := store.openRequest(session, "room", "agent-qa", time.Minute)
	if err != nil || created || second != first {
		t.Fatalf("expected a shared approval: %+v, created=%t, err=%v", second, created, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.waitForComputerUseShare(ctx, first); !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller: %v", err)
	}
	if status, _ := store.decision(second.ID); status != computerUseApprovalPending {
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
	if status, _ := store.decision(request.ID); status != computerUseApprovalPending {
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
			if _, err := session.Execute(ctx, "room", "", "agent-dev", computeruse.Command{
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
	h.registerComputerUseTools("agent-dev")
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
			var approval *computerUseApproval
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
				if status, _ := h.computerUseApprovals.decision(approval.ID); status != computerUseApprovalAbandoned {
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
		_, err := session.Execute(ctx, "active", "", "agent", computeruse.Command{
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
		_, err := session.Execute(ctx, "active", "", "agent", computeruse.Command{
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
