package computeruse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise the actual stdio handshake without capturing the desktop or sending input.
func TestCuaDriverDirectRuntime(t *testing.T) {
	path := os.Getenv("CSGCLAW_TEST_CUA_DRIVER")
	if path == "" {
		t.Skip("set CSGCLAW_TEST_CUA_DRIVER to the bundled macOS driver")
	}
	driver := FindCuaDriver(path)
	if driver == nil {
		t.Fatal("driver executable not found")
	}
	defer driver.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	result, err := driver.call(ctx, "check_permissions", map[string]any{"prompt": false})
	if err != nil {
		t.Fatal(err)
	}
	var permissions struct {
		Source struct {
			Direct bool `json:"direct_runtime"`
		} `json:"source"`
		Accessibility   *bool `json:"accessibility"`
		ScreenRecording *bool `json:"screen_recording"`
	}
	if err := cuaDecode(result, &permissions); err != nil {
		t.Fatal(err)
	}
	if !permissions.Source.Direct || permissions.ScreenRecording == nil || permissions.Accessibility == nil {
		t.Fatal("expected the bundled direct runtime with host permission status")
	}
}

func TestWorkspaceFrontmostPID(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_CUA_DRIVER") == "" {
		t.Skip("requires a logged-in macOS desktop")
	}
	if workspaceFrontmostPID(t.Context()) == 0 {
		t.Fatal("no active application reported by NSWorkspace")
	}
}

// Use a synthetic window with identical pixels and a new AX snapshot on
// every read. The only accepted click must target the latest private token.
func TestDesktopElementHandles(t *testing.T) {
	ctx := t.Context()
	impl := &mcp.Implementation{Name: "test", Version: "1"}
	server := mcp.NewServer(impl, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	var reads, clicks atomic.Int32
	for _, name := range []string{"list_windows", "get_window_state", "check_permissions", "click"} {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			out := map[string]any{}
			result := &mcp.CallToolResult{StructuredContent: out}
			switch name {
			case "list_windows":
				out["windows"] = []any{map[string]any{"pid": 17, "window_id": 321, "app_name": "Fixture", "bounds": map[string]int{"width": 32, "height": 32}}}
			case "get_window_state":
				result.Content = []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: buf.Bytes()}}
				if args["tree_format"] == "elements" {
					id := fmt.Sprintf("s%08x", reads.Add(1))
					out["snapshot_id"], out["ui_tree_revision"] = id, 9
					out["elements"] = []any{map[string]any{"element_token": id + ":4", "role": "AXButton", "label": "Open"}}
				}
			case "check_permissions":
				out["screen_recording"], out["accessibility"] = true, true
			case "click":
				clicks.Add(1)
				if args["element_token"] != "s00000002:4" || args["ui_tree_revision"] != float64(9) || args["x"] != nil || args["y"] != nil || args["window_id"] != float64(321) {
					t.Error("invalid AX dispatch")
				}
				out["effect"] = "dispatched"
			}
			return result, nil
		})
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client, err := mcp.NewClient(impl, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&CuaDriver{session: client})
	defer s.Close()
	if err = s.Share(ctx, "r", 1); err != nil {
		t.Fatal(err)
	}
	observe := Command{Action: "screenshot", WindowID: 1, Observe: true}
	first, err := s.Execute(ctx, "r", "a", observe)
	if err != nil || len(first.Elements) != 1 {
		t.Fatalf("first observation: %v", err)
	}
	next, err := s.Execute(ctx, "r", "a", observe)
	if err != nil || first.FrameRevision == next.FrameRevision {
		t.Fatalf("reused expired handle: %v", err)
	}
	click := Command{Action: "click", WindowID: 1, Ref: 1, FrameRevision: first.FrameRevision}
	if _, err = s.Execute(ctx, "r", "a", click); !errors.Is(err, ErrFrame) {
		t.Fatal("stale ref accepted")
	}
	click.FrameRevision = next.FrameRevision
	if _, err = s.Execute(ctx, "r", "a", click); err != nil || clicks.Load() != 1 {
		t.Fatalf("click dispatch: %v", err)
	}
}
