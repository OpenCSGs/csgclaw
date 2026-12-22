package computeruse

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCuaActionReports(t *testing.T) {
	for _, tc := range []struct {
		json, name, want string
		err              error
	}{
		{`{"status":"refused","refusal":{"code":"security_prompt_protected","message":"private"}}`, "click", "", ErrProtectedPrompt},
		{`{"effect":"refused","code":"target_focus_unconfirmed"}`, "type_text", "", ErrWindowFocus},
		{`{"status":"failed","code":"accessibility_not_trusted"}`, "press_key", "", ErrInputPermission},
		{`{"effect":"unverifiable"}`, "click", "dispatched", nil},
		{`{"status":"partial","activated":true}`, "bring_to_front", "partial", nil},
		{`{"status":"activated","activated":true,"code":"bring_to_front_exact_window_verified"}`, "bring_to_front", "verified", nil},
		{`{"status":"activated","activated":false}`, "bring_to_front", "", ErrWindowFocus},
		{`{"effect":"unknown"}`, "type_text", "", ErrUnconfirmed},
		{`not json`, "type_text", "", ErrUnconfirmed},
	} {
		t.Run(tc.json, func(t *testing.T) {
			result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: tc.json}}}
			got, err := actionEffect(tc.name, result)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("got %q %v", got, err)
			}
		})
	}
	if err := cuaError("invalid_coordinates"); !strings.Contains(err.Error(), "invalid_coordinates") || errors.Is(err, ErrWindowUnsupported) {
		t.Fatal(err)
	}
	if strings.Contains(cuaError("secret=private text").Error(), "private") {
		t.Fatal("raw error leaked")
	}
}

func TestCuaScrollFrameAndScope(t *testing.T) {
	d := &windowDriver{}
	s := New(d)
	defer s.Close()
	ctx := t.Context()
	if err := s.Share(ctx, "r", 42); err != nil {
		t.Fatal(err)
	}
	frame, err := s.Execute(ctx, "r", "a", Command{Action: "screenshot", WindowID: 42})
	if err != nil {
		t.Fatal(err)
	}
	delta := -5
	c := Command{Action: "scroll", X: 45, Y: 120, DeltaY: &delta, WindowID: 42}
	if _, err = s.Execute(ctx, "r", "a", c); !errors.Is(err, ErrFrame) {
		t.Fatal("accepted missing revision")
	}
	c.FrameRevision = frame.FrameRevision
	c.Foreground = true
	if _, err = s.Execute(ctx, "r", "a", c); !errors.Is(err, ErrScope) {
		t.Fatal("allowed foreground delivery on restricted share")
	}
	c.Foreground = false
	if _, err = s.Execute(ctx, "r", "a", c); err != nil || d.last.windowBounds == nil {
		t.Fatalf("window scroll: %v", err)
	}
	if _, err = s.Execute(ctx, "r", "a", c); !errors.Is(err, ErrFrame) {
		t.Fatal("scroll did not invalidate revision")
	}
	if err := (Command{Action: "scroll", Y: -5}).Validate(); err != nil {
		t.Fatal(err)
	}
	delta = 31
	if c.Validate() == nil {
		t.Fatal("invalid delta accepted")
	}
}

func TestCuaWindowLocatorAndGrant(t *testing.T) {
	d := &CuaDriver{}
	w := cuaWindow{cuaWindowKey: cuaWindowKey{PID: 41, ID: 77}, Title: "Tab A", App: "Browser"}
	update := func(rows ...cuaWindow) uint32 {
		t.Helper()
		if err := d.updateWindows(rows); err != nil {
			t.Fatal(err)
		}
		return d.windowIDs[w.cuaWindowKey]
	}
	id := update(w)
	before := d.windows[id]
	token := before.selection
	d.captures[id] = cuaCapture{width: 200, height: 100}
	other := w
	other.ID++
	if update(other, w) != id || d.windows[id].selection != token || d.captures[id].width == 0 {
		t.Fatal("unrelated window invalidated grant")
	}
	w.Title = "Tab B"
	if update(w) != id || d.windows[id].selection == token || d.captures[id].width != 0 {
		t.Fatal("title change must preserve locator but invalidate grant and capture")
	}
	if err := before.checkCapture(d.windows[id]); err != ErrWindowGone {
		t.Fatalf("replacement: %v", err)
	}
	w.Title = "Tab A"
	if update(w) != id || d.windows[id].selection == token {
		t.Fatal("old grant revived")
	}
	update()
	if err := before.checkCapture(d.windows[id]); err != errWindowClosed {
		t.Fatalf("mid-capture close: %v", err)
	}
	if update(w) == id {
		t.Fatal("reopened window reused locator")
	}
}

func TestCuaDeliveryScope(t *testing.T) {
	w := cuaWindow{cuaWindowKey: cuaWindowKey{PID: 4, ID: 8}, App: "Google Chrome"}
	for _, action := range []string{"click", "double_click", "drag", "type", "scroll"} {
		c := Command{Action: action, WindowID: 1}
		if !preferForeground(c, w, w.cuaWindowKey) || preferForeground(c, w, cuaWindowKey{PID: 4, ID: 9}) {
			t.Fatal(action)
		}
		c.windowBinding = "restricted"
		if preferForeground(c, w, w.cuaWindowKey) {
			t.Fatal("auto-fronted restricted window")
		}
	}
}

func TestResolveActivePID(t *testing.T) {
	for _, tc := range []struct {
		apps        []cuaApp
		want        uint32
		useFallback bool
	}{
		{[]cuaApp{{42, true}}, 42, false},
		{[]cuaApp{{42, false}}, 17, true},
		{[]cuaApp{{42, true}, {8, true}}, 0, false},
		{[]cuaApp{{0, true}}, 0, false},
	} {
		called := false
		got := resolveActivePID(t.Context(), tc.apps, func(context.Context) uint32 { called = true; return 17 })
		if got != tc.want || called != tc.useFallback {
			t.Fatalf("apps=%v got=%d fallback=%v", tc.apps, got, called)
		}
	}
	if !errors.Is(cuaError("capture_expired"), ErrFrame) {
		t.Fatal("expired capture should request a fresh frame")
	}
}
