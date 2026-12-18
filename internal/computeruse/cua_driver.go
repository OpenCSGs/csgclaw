package computeruse

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type CuaDriver struct {
	path        string
	environment []string
	session     *mcp.ClientSession
	windowIDs   map[cuaWindowKey]uint32
	windows     map[uint32]cuaWindow
	captures    map[uint32][2]int
	nextID      uint32
}

type cuaWindowKey struct {
	PID uint32 `json:"pid"`
	ID  uint64 `json:"window_id"`
}

type cuaWindow struct {
	cuaWindowKey
	Title    string `json:"title"`
	App      string `json:"app_name"`
	Kind     string `json:"kind"`
	OnScreen *bool  `json:"is_on_screen"`
	Bounds   struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"bounds"`
	selection string
}

func (w cuaWindow) bounds() [4]int {
	return [4]int{int(w.Bounds.X), int(w.Bounds.Y), int(w.Bounds.Width), int(w.Bounds.Height)}
}

func FindCuaDriver(path string) *CuaDriver {
	if path != "" {
		executable, err := exec.LookPath(path)
		if err != nil {
			return nil
		}
		return &CuaDriver{path: executable}
	}
	name := "cua-driver"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if self, err := os.Executable(); err == nil {
		if executable, err := exec.LookPath(filepath.Join(filepath.Dir(self), name)); err == nil {
			return &CuaDriver{path: executable}
		}
	}
	if executable, err := exec.LookPath(name); err == nil {
		return &CuaDriver{path: executable}
	}
	return nil
}

func (d *CuaDriver) Close() error {
	d.windowIDs, d.windows, d.captures = nil, nil, nil
	if d.session == nil {
		return nil
	}
	session := d.session
	d.session = nil
	return session.Close()
}

func (d *CuaDriver) call(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	if d.session == nil {
		cmd := exec.Command(d.path, "mcp")
		cmd.Env = d.environment
		if cmd.Env == nil {
			cmd.Env = desktopEnvironment()
		}
		cmd.Env = append(cmd.Env, "CUA_DRIVER_RS_TELEMETRY_ENABLED=0", "CUA_DRIVER_RS_UPDATE_CHECK=0")
		cmd.Stderr = io.Discard
		client := mcp.NewClient(&mcp.Implementation{Name: "CSGClaw Computer Use", Version: "1"}, nil)
		session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, ErrDesktopDependency
		}
		d.session = session
	}
	result, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		_ = d.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrDisplayUnavailable
	}
	var status struct {
		Code   string `json:"code"`
		Effect string `json:"effect"`
	}
	_ = cuaDecode(result, &status)
	if result.IsError || status.Effect == "refused" || status.Effect == "failed" {
		return nil, cuaError(status.Code)
	}
	return result, nil
}

func cuaDecode(result *mcp.CallToolResult, output any) error {
	if result.StructuredContent != nil {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, output)
	}
	for _, content := range result.Content {
		if block, ok := content.(*mcp.TextContent); ok && json.Valid([]byte(block.Text)) {
			return json.Unmarshal([]byte(block.Text), output)
		}
	}
	return errors.New("Cua Driver returned no structured result")
}

func cuaError(code string) error {
	switch code {
	case "window_id_not_found", "window_owner_pid_mismatch", "window_not_found", "pid_not_found":
		return ErrWindowGone
	case "stale_revision", "screenshot_context_missing", "px_frame_mismatch":
		return ErrWindowChanged
	case "accessibility_permission_denied", "accessibility_not_trusted":
		return ErrInputPermission
	case "screen_capture_permission_denied", "screen_recording_permission_denied":
		return ErrScreenPermission
	case "display_unavailable", "no_display":
		return ErrDisplayUnavailable
	default:
		return ErrWindowUnsupported
	}
}

func (d *CuaDriver) list(ctx context.Context) error {
	result, err := d.call(ctx, "list_windows", map[string]any{"on_screen_only": true})
	if err != nil {
		return err
	}
	var state struct {
		Windows []cuaWindow `json:"windows"`
	}
	if err := cuaDecode(result, &state); err != nil {
		return err
	}
	ids := make(map[cuaWindowKey]uint32, len(state.Windows))
	windows := make(map[uint32]cuaWindow, len(state.Windows))
	for _, window := range state.Windows {
		if window.ID == 0 || window.PID == 0 || window.Kind == "window_sharing_indicator" ||
			(window.OnScreen != nil && !*window.OnScreen) {
			continue
		}
		id := d.windowIDs[window.cuaWindowKey]
		old := d.windows[id]
		if id == 0 || old.App != window.App || old.Title != window.Title {
			d.nextID++
			id = d.nextID
			var token [32]byte
			if _, err := rand.Read(token[:]); err != nil {
				return err
			}
			window.selection = hex.EncodeToString(token[:])
		} else {
			window.selection = old.selection
		}
		ids[window.cuaWindowKey], windows[id] = id, window
	}
	if d.captures == nil {
		d.captures = make(map[uint32][2]int)
	}
	for id := range d.captures {
		if _, exists := windows[id]; !exists {
			delete(d.captures, id)
		}
	}
	d.windowIDs, d.windows = ids, windows
	return nil
}

func (d *CuaDriver) Execute(ctx context.Context, cmd Command) ([]byte, error) {
	if err := cmd.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Drain an input call before the Session hands control to another party.
	// The subprocess receives EOF on transport failure or session teardown.
	callContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	output, err := d.execute(callContext, ctx, cmd)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return output, err
}

func (d *CuaDriver) execute(ctx, request context.Context, cmd Command) ([]byte, error) {
	var window cuaWindow
	if cmd.Action == "list_windows" || cmd.WindowID != 0 {
		if err := d.list(ctx); err != nil {
			return nil, err
		}
	}
	if cmd.Action == "list_windows" {
		type entry struct {
			ID        uint32 `json:"id"`
			Title     string `json:"title"`
			Selection string `json:"selection,omitempty"`
		}
		entries := make([]entry, 0, len(d.windows))
		for id, candidate := range d.windows {
			item := entry{ID: id, Title: candidate.Title}
			if cmd.windowSelection != "" {
				item.Selection = candidate.selection
			}
			entries = append(entries, item)
		}
		slices.SortFunc(entries, func(a, b entry) int { return cmp.Compare(a.ID, b.ID) })
		return json.Marshal(entries)
	}
	if cmd.WindowID != 0 {
		window = d.windows[cmd.WindowID]
		if window.ID == 0 || (cmd.windowIdentity != "" && cmd.windowIdentity != window.selection) ||
			(cmd.windowSelection != "" && cmd.windowSelection != window.selection) {
			return nil, ErrWindowGone
		}
		if cmd.windowBounds != nil && *cmd.windowBounds != window.bounds() {
			return nil, ErrWindowChanged
		}
	}
	switch cmd.Action {
	case "screenshot", "bind_window":
		image, err := d.screenshot(ctx, cmd.WindowID, window)
		if err != nil {
			return nil, err
		}
		if cmd.Action == "bind_window" {
			return []byte(window.selection), nil
		}
		return image, nil
	}
	if err := request.Err(); err != nil {
		return nil, err
	}
	return d.action(ctx, cmd, window)
}

func (d *CuaDriver) screenshot(ctx context.Context, id uint32, window cuaWindow) ([]byte, error) {
	name := "get_desktop_state"
	args := map[string]any{"max_image_dimension": 0}
	if id != 0 {
		name = "get_window_state"
		args["pid"], args["window_id"] = window.PID, window.ID
		args["include_accessibility_tree"] = false
	}
	result, err := d.call(ctx, name, args)
	if err != nil {
		return nil, err
	}
	for _, content := range result.Content {
		image, ok := content.(*mcp.ImageContent)
		if !ok || image.MIMEType != "image/png" {
			continue
		}
		size, err := png.DecodeConfig(bytes.NewReader(image.Data))
		if err != nil || size.Width <= 0 || size.Height <= 0 {
			return nil, errors.New("Cua Driver returned an invalid screenshot")
		}
		if id != 0 {
			bounds := window.bounds()
			if bounds[2] <= 0 || bounds[3] <= 0 {
				return nil, ErrWindowChanged
			}
			if err := d.list(ctx); err != nil {
				return nil, err
			}
			if current := d.windows[id]; current.selection != window.selection || current.bounds() != bounds {
				return nil, ErrWindowChanged
			}
			header, _ := json.Marshal(bounds)
			d.captures[id] = [2]int{size.Width, size.Height}
			return append(append(header, '\n'), image.Data...), nil
		}
		if d.captures == nil {
			d.captures = make(map[uint32][2]int)
		}
		d.captures[0] = [2]int{size.Width, size.Height}
		return image.Data, nil
	}
	return nil, errors.New("Cua Driver returned no PNG screenshot")
}

func (d *CuaDriver) action(ctx context.Context, cmd Command, window cuaWindow) ([]byte, error) {
	target := map[string]any{"kind": "desktop", "display_id": "primary"}
	mode := "foreground"
	if cmd.WindowID != 0 {
		target = map[string]any{"kind": "window", "pid": window.PID, "window_id": window.ID}
		mode = "background"
	}
	name := cmd.Action
	args := map[string]any{"target": target, "delivery_mode": mode}
	size := d.captures[cmd.WindowID]
	inside := func(x, y int) bool { return x >= 0 && y >= 0 && x < size[0] && y < size[1] }
	switch cmd.Action {
	case "click", "double_click", "move", "drag":
		if !inside(cmd.X, cmd.Y) || (cmd.Action == "drag" && !inside(cmd.ToX, cmd.ToY)) {
			return nil, ErrFrame
		}
		button := cmd.Button
		if button == "" {
			button = "left"
		}
		switch cmd.Action {
		case "drag":
			args["from_x"], args["from_y"], args["to_x"], args["to_y"] = cmd.X, cmd.Y, cmd.ToX, cmd.ToY
			args["button"] = button
		case "move":
			name = "move_cursor"
			args["x"], args["y"] = cmd.X, cmd.Y
		default:
			name = "click"
			args["x"], args["y"], args["button"] = cmd.X, cmd.Y, button
			if cmd.Action == "double_click" {
				args["count"] = 2
			}
		}
	case "activate_window":
		name, args = "bring_to_front", map[string]any{"pid": window.PID, "window_id": window.ID}
	case "key", "window_next", "window_previous":
		keys := append([]string(nil), cmd.Keys...)
		if cmd.Action != "key" {
			keys = []string{"alt", "tab"}
			if runtime.GOOS == "darwin" {
				keys = []string{"cmd", "`"}
			}
			if cmd.Action == "window_previous" {
				keys = append([]string{"shift"}, keys...)
			}
		}
		for i, key := range keys {
			switch strings.ToLower(key) {
			case "command":
				keys[i] = "cmd"
			case "win", "super":
				if runtime.GOOS == "darwin" {
					keys[i] = "cmd"
				}
			}
		}
		if cmd.WindowID != 0 && (len(keys) > 2 || (len(keys) == 2 && keys[0] != "shift")) {
			return nil, ErrWindowUnsupported
		}
		if len(keys) == 1 {
			name, args["key"] = "press_key", keys[0]
		} else {
			name, args["keys"] = "hotkey", keys
		}
	case "scroll":
		if cmd.Y == 0 {
			return nil, nil
		}
		amount, direction := cmd.Y, "up"
		if amount < 0 {
			amount, direction = -amount, "down"
		}
		args["direction"], args["amount"] = direction, amount
	case "type":
		name, args["text"], args["literal"] = "type_text", cmd.Text, true
	case "clipboard_read":
		args = map[string]any{"include_text": true}
	case "clipboard_write":
		args = map[string]any{"text": cmd.Text}
	default:
		return nil, fmt.Errorf("invalid desktop action %s", cmd.Action)
	}
	result, err := d.call(ctx, name, args)
	if err != nil || cmd.Action != "clipboard_read" {
		return nil, err
	}
	var clipboard struct {
		Text string `json:"text"`
	}
	if err := cuaDecode(result, &clipboard); err != nil {
		return nil, err
	}
	return []byte(clipboard.Text), nil
}
