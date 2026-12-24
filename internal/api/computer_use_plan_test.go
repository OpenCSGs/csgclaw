package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/computeruse"
	"csgclaw/internal/config"
	"csgclaw/internal/im"
	"csgclaw/internal/llm"
)

func TestDesktopPlanMCP(t *testing.T) {
	h := newAppTaskTestHandler(t)
	driver := &computerUseTestDriver{}
	s := computeruse.New(driver)
	defer s.Close()
	h.computerUseOnce.Do(func() { h.computerUseSession = s })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Desktop", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Share(t.Context(), room.ID, 0); err != nil {
		t.Fatal(err)
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	args := map[string]any{"action": "observe", "room_id": room.ID, "window_id": 42}
	var result map[string]any
	callTaskTool(t, client, "computer_use", args, &result)
	if result["image_bytes"] == float64(0) {
		t.Fatal("missing pixel fallback")
	}
	args["action"] = "run"
	args["frame_revision"] = result["frame_revision"]
	click := map[string]any{"action": "click", "x": 10, "y": 10}
	before := len(driver.commands)
	for _, bad := range []any{click, map[string]any{"action": "key", "keys": []string{"enter"}}, map[string]any{"action": "wait_for", "condition": "bad"}} {
		args["steps"] = []any{click, bad}
		denyTaskTool(t, client, "computer_use", args)
		if len(driver.commands) != before {
			t.Fatal("executed invalid prefix")
		}
	}
	args["steps"] = []any{click, map[string]any{"action": "key", "keys": []string{"down"}}, map[string]any{"action": "screenshot"}}
	callTaskTool(t, client, "computer_use", args, &result)
	if result["completed_steps"] != float64(3) || len(driver.commands) != before+6 {
		t.Fatalf("unexpected plan: %v", result)
	}
	for _, cmd := range driver.commands[before:] {
		if cmd.WindowID != 42 || cmd.ExpectedShare != s.State(room.ID).ShareID {
			t.Fatal("lost original grant")
		}
	}
	denyTaskTool(t, client, "computer_use", args)
	args = map[string]any{"room_id": room.ID, "action": "wait_for", "condition": "window_opened", "label": "Editor"}
	callTaskTool(t, client, "computer_use", args, &result)
	if result["matched"] != true || result["window_id"] != float64(42) {
		t.Fatal(result)
	}
	args["condition"] = "window_closed"
	args["window_id"] = 99
	callTaskTool(t, client, "computer_use", args, &result)
	if result["matched"] != true {
		t.Fatal(result)
	}
	args = map[string]any{"room_id": room.ID, "action": "screenshot", "send_to_chat": false, "window_id": 42}
	var observed, after map[string]any
	callTaskTool(t, client, "computer_use", args, &observed)
	args["send_to_chat"] = true
	if err := normalizeDesktopArgs(args); err != nil {
		t.Fatalf("explicit screenshot delivery was rejected: %v", err)
	}
	args = map[string]any{"room_id": room.ID, "action": "key", "key": "down", "window_id": 42, "frame_revision": observed["frame_revision"]}
	callTaskTool(t, client, "computer_use", args, &after)
	if after["frame_revision"] == nil || after["frame_revision"] == observed["frame_revision"] {
		t.Fatalf("missing fresh revision: %v", after)
	}

}

func TestDesktopNavigationStop(t *testing.T) {
	s := computeruse.New(&computerUseTestDriver{})
	defer s.Close()
	if err := s.Share(t.Context(), "room", 42); err != nil {
		t.Fatal(err)
	}
	e := computeruse.Executor{Session: s, Room: "room", Share: s.State("room").ShareID, Agent: "a"}
	_, err := navigateDesktop(t.Context(), e, 42, "heading", func(ctx context.Context, _ string, _ computeruse.Result, _ []string) (string, error) {
		if err := s.Stop("room", e.Share); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		return "down", nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("not canceled: %v", err)
	}
}

func TestDesktopImageCoordinates(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 512, 512))
	rng := rand.New(rand.NewPCG(42, 12))
	for i := 0; i < len(img.Pix); i += 4 {
		for j := 0; j < 3; j++ {
			img.Pix[i+j] = byte(rng.Uint32())
		}
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	data, mime := desktopImage(computeruse.Result{Data: buf.Bytes(), Width: 512, Height: 512})
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if mime != "image/jpeg" || err != nil || cfg.Width != 512 || cfg.Height != 512 || len(data) >= buf.Len() {
		t.Fatalf("bad compression %s %v", mime, err)
	}
}

func TestDesktopNavigationRejectsUnexpectedDecision(t *testing.T) {
	d := &computerUseTestDriver{}
	s := computeruse.New(d)
	defer s.Close()
	if err := s.Share(t.Context(), "room", 42); err != nil {
		t.Fatal(err)
	}
	e := computeruse.Executor{Session: s, Room: "room", Share: s.State("room").ShareID, Agent: "a"}
	result, err := navigateDesktop(t.Context(), e.Guarded(), 42, "heading", func(ctx context.Context, goal string, frame computeruse.Result, history []string) (string, error) {
		if frame.FrameRevision == 0 || len(history) != 0 || goal != "heading" {
			t.Fatal("unexpected observation")
		}
		return "click", nil
	})
	if err != nil || result == nil || len(d.commands) != 2 || d.commands[1].Action != "screenshot" {
		t.Fatalf("unexpected delegated action: %v", err)
	}
}

type desktopModelFixture struct{ base string }

func (f desktopModelFixture) ResolvedAgentProfile(string) (agent.AgentProfile, error) {
	return agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "fixture", APIKey: "fixture-only", BaseURL: f.base, ProfileComplete: true}, nil
}

func TestDesktopModelIsolatedRequest(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string
				Content any
			}
			Tools []any
			Model string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 || len(req.Tools) != 0 || req.Model != "fixture" {
			t.Error("unexpected planner context")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"found"}}]}`)
	}))
	defer upstream.Close()
	h := &Handler{llm: llm.NewService(config.ModelConfig{}, desktopModelFixture{upstream.URL})}
	t.Setenv("CSGCLAW_DESKTOP_MODEL", "")
	if _, err := h.desktopNavigator(t.Context(), "a"); err == nil {
		t.Fatal("planner active by default")
	}
	t.Setenv("CSGCLAW_DESKTOP_MODEL", "inherit")
	ctx, err := h.desktopNavigator(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	direction, err := h.desktopDecision("a")(ctx, "heading", computeruse.Result{Data: []byte("fixture")}, nil)
	if err != nil || direction != "found" {
		t.Fatalf("planner failed: %v", err)
	}
}

func TestDesktopPlanConditions(t *testing.T) {
	h := newAppTaskTestHandler(t)
	d := &computerUseTestDriver{}
	s := computeruse.New(d)
	defer s.Close()
	h.computerUseOnce.Do(func() { h.computerUseSession = s })
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Conditions", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Share(t.Context(), room.ID, 42); err != nil {
		t.Fatal(err)
	}
	registerDesktopFixture(h, room.ID, "agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	type step = map[string]any
	key := step{"action": "key", "keys": []string{"down"}}
	args := step{"room_id": room.ID, "action": "run"}
	for _, gate := range []step{
		{"action": "wait_for", "condition": "element_enabled", "label": "Search", "timeout_ms": 30},
		{"action": "scroll_until", "label": "Search", "delta_y": -4},
		{"action": "click", "label": "Search"},
	} {
		before := len(d.commands)
		args["steps"] = []step{gate, key}
		var result map[string]any
		callTaskTool(t, client, "computer_use", args, &result)
		if result["stopped"] != true || result["completed_steps"] != float64(0) || result["frame_revision"] == nil {
			t.Fatalf("unexpected stop: %v", result)
		}
		for _, cmd := range d.commands[before:] {
			if cmd.Action != "screenshot" {
				t.Fatalf("input after failed condition %s", cmd.Action)
			}
		}
	}
	before := len(d.commands)
	args["steps"] = []step{key, {"action": "type", "text": "unsafe"}}
	denyTaskTool(t, client, "computer_use", args)
	if len(d.commands) != before {
		t.Fatal("invalid suffix dispatched input")
	}
}

func TestDesktopPlanPreflightWindowOpened(t *testing.T) {
	args := map[string]any{"steps": []any{map[string]any{"action": "key", "keys": []string{"down"}}, map[string]any{"action": "wait_for", "condition": "window_opened", "label": "Editor"}}}
	base := computeruse.Command{WindowID: 42}
	if _, err := parseDesktopPlan(args, base, true); !errors.Is(err, computeruse.ErrScope) {
		t.Fatalf("window share: %v", err)
	}
	if _, err := parseDesktopPlan(args, base, false); err != nil {
		t.Fatalf("full share: %v", err)
	}
}

func TestDesktopPlanRequiresChangeBaseline(t *testing.T) {
	type step = map[string]any
	changed := step{"action": "wait_for", "condition": "screen_changed"}
	activate := step{"action": "activate_window"}
	for _, steps := range [][]any{{activate, changed}, {activate, step{"action": "wait_for", "condition": "window_opened", "label": "Editor"}, changed}} {
		if _, err := parseDesktopPlan(step{"steps": steps}, computeruse.Command{WindowID: 42}, false); !errors.Is(err, computeruse.ErrFrame) {
			t.Fatal("missing baseline", err)
		}
	}
	if _, err := parseDesktopPlan(step{"steps": []any{activate, changed}}, computeruse.Command{WindowID: 42, FrameRevision: 1}, false); err != nil {
		t.Fatal(err)
	}
}

type protectedNavigationDriver struct{ computerUseTestDriver }

func (d *protectedNavigationDriver) Execute(ctx context.Context, c computeruse.Command) ([]byte, error) {
	if c.Action == "screenshot" {
		var b bytes.Buffer
		b.WriteString("[0,0,32,32]\n")
		err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 32, 32)))
		return b.Bytes(), err
	}
	if c.Action == "scroll" {
		return nil, computeruse.ErrProtectedPrompt
	}
	return d.computerUseTestDriver.Execute(ctx, c)
}
func TestDesktopNavigationPropagatesInputFailure(t *testing.T) {
	s := computeruse.New(&protectedNavigationDriver{})
	defer s.Close()
	if err := s.Share(t.Context(), "room", 42); err != nil {
		t.Fatal(err)
	}
	e := computeruse.Executor{Session: s, Room: "room", Share: s.State("room").ShareID, Agent: "agent"}
	_, err := navigateDesktop(t.Context(), e.Guarded(), 42, "heading", func(context.Context, string, computeruse.Result, []string) (string, error) { return "down", nil })
	if !errors.Is(err, computeruse.ErrProtectedPrompt) {
		t.Fatal(err)
	}
}
