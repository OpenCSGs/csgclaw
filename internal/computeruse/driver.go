package computeruse

import (
	"context"
	"errors"
	"os"
	"runtime"
)

var (
	ErrScreenPermission   = errors.New("grant screen recording permission to the app running CSGClaw")
	ErrInputPermission    = errors.New("grant accessibility permission to the app running CSGClaw")
	ErrDisplayUnavailable = errors.New("the driver needs an active desktop display")
	ErrWindowUnsupported  = errors.New("window targeting is unsupported by this desktop or operation")
	ErrWindowFocus        = errors.New("focus the intended window and capture a new screenshot before sending input")
	ErrWindowGone         = errors.New("the shared window closed or was replaced")
	ErrWindowChanged      = errors.New("the window moved, closed, or is covered; inspect a fresh window screenshot")
	ErrDesktopDependency  = errors.New("could not start Cua Driver; check the bundled executable and its dependencies")
)

// Driver operates the interactive desktop associated with its process.
type Driver interface {
	Execute(context.Context, Command) ([]byte, error)
}

// ErrClipboardFormat prevents temporary paste from replacing non-text clipboard data.
var ErrClipboardFormat = errors.New("clipboard contains data that cannot be restored as plain text")

var ErrClipboardChanged = errors.New("clipboard changed before temporary paste could start")

type Command struct {
	grant            *Grant
	deferredImage    bool
	focus            *bool
	plan             *planGuard
	previous         *frameReference
	elements         *[]Element
	Observe          bool `json:"-"`
	Ref              int  `json:"ref,omitempty"`
	frameIdentity    *string
	appName          *string
	effect           *string
	windowBounds     *[4]int
	windowBinding    string
	windowIdentity   string
	windowSelection  string
	CoordinateSpace  string   `json:"coordinate_space,omitempty"`
	NativeResolution bool     `json:"native_resolution,omitempty"`
	Foreground       bool     `json:"foreground,omitempty"`
	ExpectedShare    string   `json:"-"`
	WindowID         uint32   `json:"window_id,omitempty"`
	FrameRevision    uint64   `json:"frame_revision,omitempty"`
	Action           string   `json:"action"`
	X                int      `json:"x,omitempty"`
	Y                int      `json:"y,omitempty"`
	DeltaY           *int     `json:"delta_y,omitempty"`
	ToX              int      `json:"to_x,omitempty"`
	ToY              int      `json:"to_y,omitempty"`
	Button           string   `json:"button,omitempty"`
	Keys             []string `json:"keys,omitempty"`
	Text             string   `json:"text,omitempty"`
}

// RequiresFrameRevision reports whether input must reference a captured frame.
func (c Command) RequiresFrameRevision() bool {
	switch c.Action {
	case "activate_window":
		return c.FrameRevision != 0
	case "click", "double_click", "move", "drag":
		return true
	case "scroll":
		return c.DeltaY != nil || c.WindowID != 0
	case "key", "type":
		return c.WindowID != 0
	default:
		return false
	}
}

func supportsForeground(action string) bool {
	switch action {
	case "click", "double_click", "drag", "scroll", "type":
		return true
	}
	return false
}

func (c Command) Validate() error {
	if c.Ref != 0 && (c.Ref < 1 || c.Ref > 64 || c.Action != "click" || c.WindowID == 0 || c.Foreground || c.Button != "" || c.X != 0 || c.Y != 0) {
		return errors.New("ref requires a window click without coordinates, button or foreground")
	}
	if err := c.validateCoordinates(); err != nil {
		return err
	}
	if c.NativeResolution && c.Action != "screenshot" {
		return errors.New("native_resolution requires screenshot")
	}
	if c.Foreground && (c.WindowID == 0 || !supportsForeground(c.Action)) {
		return errors.New("foreground requires a window click, drag, scroll or type")
	}
	if c.DeltaY != nil && c.Action != "scroll" {
		return errors.New("delta_y requires scroll")
	}
	if c.WindowID != 0 {
		switch c.Action {
		case "screenshot", "click", "double_click", "type", "move", "drag", "key", "scroll", "activate_window", "bind_window":
		default:
			return errors.New("window targeting supports screenshot, activation, click, double_click, type, move, drag, scroll, and key")
		}
	} else if c.Action == "activate_window" || c.Action == "bind_window" {
		return errors.New("window_id is required for activation")
	}
	switch c.Action {
	case "list_windows", "bind_window", "activate_window", "screenshot", "clipboard_read", "window_next", "window_previous":
		return nil
	case "clipboard_write", "type":
		if len(c.Text) <= 32768 {
			return nil
		}
	case "click", "double_click", "move", "drag":
		if validPoint(c.X, c.Y) && (c.Action != "drag" || validPoint(c.ToX, c.ToY)) &&
			(c.Button == "" || c.Button == "left" || c.Button == "middle" || c.Button == "right") {
			return nil
		}
	case "scroll":
		if c.DeltaY != nil {
			if *c.DeltaY != 0 && *c.DeltaY >= -30 && *c.DeltaY <= 30 && validPoint(c.X, c.Y) {
				return nil
			}
		} else if c.WindowID == 0 && c.Y != 0 && c.Y >= -30 && c.Y <= 30 {
			return nil
		}
	case "key":
		if len(c.Keys) > 0 && len(c.Keys) <= 5 {
			for _, key := range c.Keys {
				if len(key) == 0 || len(key) > 20 {
					return errors.New("invalid desktop key")
				}
			}
			return nil
		}
	}
	return errors.New("invalid desktop command")
}

func validPoint(x, y int) bool {
	return x >= 0 && x < 32768 && y >= 0 && y < 32768
}

func desktopEnvironment() []string {
	// Keep the user's display and OS settings available to GUI libraries.
	keys := []string{"PATH", "HOME", "DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "WAYLAND_DISPLAY", "XDG_RUNTIME_DIR", "XDG_SESSION_TYPE", "XDG_CONFIG_HOME", "LANG", "LC_ALL", "TMPDIR", "TEMP", "TMP", "USERPROFILE", "SystemRoot", "WINDIR"}
	if runtime.GOOS == "windows" {
		keys = append(keys, "APPDATA", "LOCALAPPDATA", "COMSPEC")
	}
	var env []string
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
