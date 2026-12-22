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
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type cuaCapture struct {
	handles      []string
	treeRevision uint64

	width, height int
	id            string
	front         cuaWindowKey
}

type CuaDriver struct {
	input       *bool
	path        string
	environment []string
	session     *mcp.ClientSession
	windowIDs   map[cuaWindowKey]uint32
	windows     map[uint32]cuaWindow
	captures    map[uint32]cuaCapture
	nextID      uint32
}

type cuaWindowKey struct {
	PID uint32 `json:"pid"`
	ID  uint64 `json:"window_id"`
}

type cuaWindow struct {
	cuaWindowKey
	Z        *int   `json:"z_index"`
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
	d.windowIDs, d.windows, d.captures, d.input = nil, nil, nil, nil
	if d.session == nil {
		return nil
	}
	session := d.session
	d.session = nil
	return session.Close()
}

func (d *CuaDriver) call(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	if d.session == nil {
		launchArgs := []string{"mcp"}
		if runtime.GOOS == "darwin" {
			// Bare mcp proxies to /Applications/CuaDriver.app on macOS.
			// The bundled binary must own its runtime and use the host's grants.
			launchArgs = append(launchArgs, "--direct")
		}
		cmd := exec.Command(d.path, launchArgs...)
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
		if runtime.GOOS == "darwin" && name != "check_permissions" {
			// Report missing host permissions before attempting the first capture.
			if err := d.checkPermissions(ctx); err != nil {
				_ = d.Close()
				return nil, err
			}
		}
	}
	return d.invoke(ctx, name, args)
}

func (d *CuaDriver) invoke(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	result, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		_ = d.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrDisplayUnavailable
	}
	if _, err := readStatus(result); err != nil {
		// Older drivers can return a bare image. Never discard a refusal.
		if !errors.Is(err, ErrUnconfirmed) || (name != "get_desktop_state" && name != "get_window_state") || result.StructuredContent != nil {
			return nil, err
		}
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

// Only confirmed absence satisfies window_closed. Identity changes still revoke the grant.
var errWindowClosed = fmt.Errorf("window no longer present: %w", ErrWindowGone)

func cuaError(code string) error {
	switch code {
	case "window_id_not_found", "window_not_found", "pid_not_found":
		return errWindowClosed
	case "window_owner_pid_mismatch":
		return ErrWindowGone
	case "capture_expired":
		return ErrFrame
	case "capture_id_stale", "stale_capture", "capture_mismatch", "stale_revision", "screenshot_context_missing", "px_frame_mismatch":
		return ErrWindowChanged
	case "security_prompt_protected":
		return ErrProtectedPrompt
	case "target_focus_unconfirmed", "window_not_focused", "no_focused_element", "focus_required":
		return ErrWindowFocus
	case "window_targeting_unsupported", "unsupported_target", "unsupported_operation":
		return ErrWindowUnsupported
	case "accessibility_permission_denied", "accessibility_not_trusted":
		return ErrInputPermission
	case "screen_capture_permission_denied", "screen_recording_permission_denied":
		return ErrScreenPermission
	case "display_unavailable", "no_display":
		return ErrDisplayUnavailable
	default:
		return unknownDriverError(code)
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
	return d.updateWindows(state.Windows)
}

func (d *CuaDriver) updateWindows(rows []cuaWindow) error {
	ids := make(map[cuaWindowKey]uint32, len(rows))
	windows := make(map[uint32]cuaWindow, len(rows))
	for _, window := range rows {
		if window.ID == 0 || window.PID == 0 || window.Kind == "window_sharing_indicator" ||
			(window.OnScreen != nil && !*window.OnScreen) {
			continue
		}
		id := d.windowIDs[window.cuaWindowKey]
		old := d.windows[id]
		// Keep a stable locator for title changes, but invalidate the grant
		// and any frame taken under the previous title.
		if id == 0 || old.App != window.App {
			d.nextID++
			id = d.nextID
		}
		if old.selection == "" || old.App != window.App || old.Title != window.Title {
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
		d.captures = make(map[uint32]cuaCapture)
	}
	for id := range d.captures {
		if w, exists := windows[id]; id != 0 && (!exists || w.selection != d.windows[id].selection) {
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
		front := d.frontWindow()
		var active uint32
		if runtime.GOOS == "darwin" && cmd.windowSelection == "" {
			var err error
			active, err = d.activePID(ctx)
			if err != nil {
				return nil, err
			}
		}
		type entry struct {
			AppActive *bool  `json:"app_active,omitempty"`
			Bounds    [4]int `json:"bounds"`
			Frontmost *bool  `json:"frontmost,omitempty"`
			ID        uint32 `json:"id"`
			Title     string `json:"title"`
			App       string `json:"app,omitempty"`
			Selection string `json:"selection,omitempty"`
		}
		entries := make([]entry, 0, len(d.windows))
		for id, candidate := range d.windows {
			item := entry{ID: id, Title: candidate.Title, App: candidate.App, Bounds: candidate.bounds()}
			if active != 0 {
				v := active == candidate.PID
				item.AppActive = &v
			}
			if front.ID != 0 && candidate.Z != nil {
				v := candidate.cuaWindowKey == front
				item.Frontmost = &v
			}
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
		if window.ID == 0 {
			return nil, errWindowClosed
		}
		if (cmd.windowIdentity != "" && cmd.windowIdentity != window.selection) ||
			(cmd.windowSelection != "" && cmd.windowSelection != window.selection) {
			return nil, ErrWindowGone
		}
		if g := cmd.grant; g != nil {
			key := WindowKey(window.Title)
			if (g.ExpectedApp != "" && g.ExpectedApp != window.App) || (g.WindowKey != "" && g.WindowKey != key) {
				return nil, ErrWindowGone
			}
			if g.Remember {
				if g.Application != "" {
					for otherID, other := range d.windows {
						if otherID != cmd.WindowID && other.App == window.App && (g.WindowKey == "" || other.Title == window.Title) {
							return nil, ErrWindowGone
						}
					}
				}
				if err := cmd.BindApplication(window.App, applicationID(ctx, window.PID)); err != nil {
					return nil, err
				}
			}
			g.WindowKey = key
		}
		if cmd.appName != nil {
			*cmd.appName = window.App
		}
		if cmd.windowBounds != nil && (*cmd.windowBounds != window.bounds() || d.captures[cmd.WindowID].width == 0) {
			return nil, ErrWindowChanged
		}
	}
	switch cmd.Action {
	case "screenshot", "bind_window":
		image, err := d.screenshot(ctx, cmd.WindowID, window, cmd.NativeResolution, cmd.elements)
		if err != nil {
			return nil, err
		}
		if cmd.Action == "bind_window" {
			return []byte(window.selection), nil
		}
		if cmd.focus != nil && cmd.WindowID != 0 {
			if runtime.GOOS != "darwin" {
				return nil, ErrWindowUnsupported
			}
			active, err := d.activePID(ctx)
			if err != nil {
				return nil, err
			}
			*cmd.focus = active == window.PID && d.frontWindow() == window.cuaWindowKey
		}
		if cmd.frameIdentity != nil {
			// A new title or front window must invalidate old agent observations
			// even when the PNG and geometry happen to be identical.
			if cmd.WindowID != 0 {
				*cmd.frameIdentity = window.selection
			} else if front := d.captures[0].front; front.ID != 0 {
				*cmd.frameIdentity = d.windows[d.windowIDs[front]].selection
			}
		}
		return image, nil
	}
	if err := request.Err(); err != nil {
		return nil, err
	}
	return d.action(ctx, request, cmd, window)
}

// Recheck the window after get_window_state, which can race with a close.
func (w cuaWindow) checkCapture(current cuaWindow) error {
	switch {
	case current.ID == 0:
		return errWindowClosed
	case current.selection != w.selection:
		return ErrWindowGone
	case current.bounds() != w.bounds():
		return ErrWindowChanged
	default:
		return nil
	}
}

func (d *CuaDriver) screenshot(ctx context.Context, id uint32, window cuaWindow, native bool, controls *[]Element) ([]byte, error) {
	name := "get_desktop_state"
	limit := 0
	if !native {
		limit = 1440
	}
	args := map[string]any{"max_image_dimension": limit}
	var before cuaWindowKey
	if runtime.GOOS == "darwin" && id == 0 {
		if err := d.list(ctx); err != nil {
			return nil, err
		}
		before = d.frontWindow()
	}
	if id != 0 {
		name = "get_window_state"
		args["pid"], args["window_id"] = window.PID, window.ID
		args["include_accessibility_tree"] = false
		if controls != nil && runtime.GOOS == "darwin" {
			args["include_accessibility_tree"] = true
			args["tree_format"] = "elements"
			args["max_elements"] = 200
			args["max_depth"] = 12
		}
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
		var meta struct {
			ID     string `json:"capture_id"`
			Width  int    `json:"screenshot_width"`
			Height int    `json:"screenshot_height"`
		}
		_ = cuaDecode(result, &meta)
		if (meta.Width != 0 && meta.Width != size.Width) || (meta.Height != 0 && meta.Height != size.Height) {
			return nil, ErrWindowChanged
		}
		capture := cuaCapture{width: size.Width, height: size.Height, id: meta.ID}
		if runtime.GOOS == "darwin" && id == 0 {
			if err := d.list(ctx); err != nil {
				return nil, err
			}
			// Do not authorize typing if the front window changed during capture.
			if before == d.frontWindow() {
				capture.front = before
			}
		}
		if id != 0 {
			bounds := window.bounds()
			if bounds[2] <= 0 || bounds[3] <= 0 {
				return nil, ErrWindowChanged
			}
			if err := d.list(ctx); err != nil {
				return nil, err
			}
			if err := window.checkCapture(d.windows[id]); err != nil {
				return nil, err
			}
			if controls != nil {
				var tree windowTree
				if cuaDecode(result, &tree) == nil && tree.Revision != nil {
					*controls, capture.handles = tree.controls()
					if len(capture.handles) > 0 {
						capture.treeRevision = *tree.Revision

					}
				}
			}
			header, _ := json.Marshal(bounds)
			d.captures[id] = capture
			return append(append(header, '\n'), image.Data...), nil
		}
		if d.captures == nil {
			d.captures = make(map[uint32]cuaCapture)
		}
		d.captures[0] = capture
		return image.Data, nil
	}
	return nil, errors.New("Cua Driver returned no PNG screenshot")
}

func (d *CuaDriver) action(ctx, request context.Context, cmd Command, window cuaWindow) ([]byte, error) {
	target := map[string]any{"kind": "desktop", "display_id": "primary"}
	mode := "foreground"
	if cmd.WindowID != 0 {
		target = map[string]any{"kind": "window", "pid": window.PID, "window_id": window.ID}
		mode = "background"
		if cmd.Action == "type" && runtime.GOOS != "darwin" {
			return nil, ErrWindowUnsupported
		}
		if cmd.Foreground || (runtime.GOOS == "darwin" && preferForeground(cmd, window, d.frontWindow())) {
			if runtime.GOOS != "darwin" {
				return nil, ErrWindowUnsupported
			}
			mode = "foreground"
		}
	}
	name := cmd.Action
	args := map[string]any{"target": target, "delivery_mode": mode}
	size := d.captures[cmd.WindowID]
	inside := func(x, y int) bool { return x >= 0 && y >= 0 && x < size.width && y < size.height }
	switch cmd.Action {
	case "click", "double_click", "move", "drag":
		if cmd.Ref > 0 {
			if cmd.Ref > len(size.handles) {
				return nil, ErrFrame
			}
			args = map[string]any{"pid": window.PID, "window_id": window.ID, "element_token": size.handles[cmd.Ref-1], "ui_tree_revision": size.treeRevision}
			break
		}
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
			if size.id != "" && runtime.GOOS == "darwin" {
				args["capture_id"] = size.id
			}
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
		amount, direction := cmd.Y, "up"
		if cmd.DeltaY != nil {
			if !inside(cmd.X, cmd.Y) {
				return nil, ErrFrame
			}
			args["x"], args["y"] = cmd.X, cmd.Y
			amount = *cmd.DeltaY
		} else if runtime.GOOS == "darwin" {
			if size.width == 0 || size.height == 0 {
				return nil, ErrFrame
			}
			args["x"], args["y"] = size.width/2, size.height/2
		}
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
	if runtime.GOOS == "darwin" && cmd.Action != "clipboard_read" && cmd.Action != "clipboard_write" {
		if d.session == nil {
			return nil, ErrFrame
		}
		if err := d.checkPermissions(ctx); err != nil {
			return nil, err
		}
		if !*d.input {
			return nil, ErrInputPermission
		}
		if cmd.Action == "type" || cmd.Action == "key" || (cmd.WindowID != 0 && mode == "foreground") {
			targetWindow := window.cuaWindowKey
			if cmd.WindowID == 0 {
				targetWindow = size.front
			}
			active, err := d.activePID(ctx)
			if err != nil {
				return nil, err
			}
			if active == 0 {
				return nil, fmt.Errorf("%w; macOS could not identify the active app. Ask the user to focus the target application", ErrWindowFocus)
			}
			if active != targetWindow.PID {
				return nil, ErrWindowFocus
			}
			if err := d.list(ctx); err != nil {
				return nil, err
			}
			if targetWindow.ID == 0 || d.frontWindow() != targetWindow {
				return nil, ErrWindowFocus
			}
			if cmd.WindowID != 0 {
				if w := d.windows[cmd.WindowID]; w.selection != window.selection || w.bounds() != window.bounds() {
					return nil, ErrWindowChanged
				}
			}
		}
	}
	if err := request.Err(); err != nil {
		return nil, err
	}
	result, err := d.call(ctx, name, args)
	if err != nil {
		if errors.Is(err, ErrWindowUnsupported) && cmd.WindowID != 0 && mode == "background" && cmd.windowBinding == "" && runtime.GOOS == "darwin" && supportsForeground(cmd.Action) {
			return nil, fmt.Errorf("%w; check the result, activate window %d, capture it again and use foreground=true only if needed", err, cmd.WindowID)
		}
		return nil, err
	}
	if cmd.Action != "clipboard_read" {
		effect, err := actionEffect(name, result)
		if cmd.effect != nil {
			*cmd.effect = effect
		}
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

// Only use the documented stacking order. Map iteration order is arbitrary.
func (d *CuaDriver) frontWindow() cuaWindowKey {
	var top cuaWindow
	for _, w := range d.windows {
		if w.Z != nil && (top.Z == nil || *w.Z > *top.Z) {
			top = w
		}
	}
	return top.cuaWindowKey
}

// Decide once, before dispatch. Never replay an input based on an uncertain result.
func preferForeground(c Command, w cuaWindow, front cuaWindowKey) bool {
	if c.windowBinding != "" || c.WindowID == 0 || !supportsForeground(c.Action) || front.ID == 0 || front != w.cuaWindowKey {
		return false
	}
	switch strings.ToLower(w.App) {
	case "google chrome", "chromium", "microsoft edge", "brave browser", "electron", "visual studio code", "slack", "feishu", "lark", "飞书", "csgclaw":
		return true
	}
	return false
}

// An always-on-top window can belong to an inactive process. Check both
// signals before keyboard input and discard all unrelated app metadata.
func (d *CuaDriver) activePID(ctx context.Context) (uint32, error) {
	r, err := d.call(ctx, "list_apps", map[string]any{})
	if err != nil {
		return 0, err
	}
	var state struct{ Apps []cuaApp }
	if err := cuaDecode(r, &state); err != nil {
		return 0, err
	}
	return resolveActivePID(ctx, state.Apps, workspaceFrontmostPID), nil
}

type cuaApp struct {
	PID    uint32
	Active bool
}

func resolveActivePID(ctx context.Context, apps []cuaApp, fallback func(context.Context) uint32) uint32 {
	var active uint32
	for _, app := range apps {
		if !app.Active {
			continue
		}
		if app.PID == 0 || (active != 0 && active != app.PID) {
			return 0
		}
		active = app.PID
	}
	if active == 0 {
		// list_apps can report no active process in a live GUI session. Never
		// guess from z-order or override conflicting active PIDs above.
		active = fallback(ctx)
	}
	return active
}

func workspaceFrontmostPID(ctx context.Context) uint32 {
	if runtime.GOOS != "darwin" {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e",
		`ObjC.import("AppKit"); $.NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier`)
	cmd.Env = desktopEnvironment()
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 31)
	if err != nil {
		return 0
	}
	return uint32(pid)
}
