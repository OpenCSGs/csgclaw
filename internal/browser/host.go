package browser

import (
	"context"
	"errors"

	"github.com/go-rod/rod/lib/proto"
)

// errStaleElement marks an accessibility ref whose DOM node no longer exists.
// Callers must refresh the snapshot before retrying.
var errStaleElement = errors.New("element is stale; call browser_snapshot again")

var errUnsupportedKey = errors.New("unsupported browser key")
var errNoContentSize = errors.New("browser content size is unavailable")

// errDesktopViewport explains why resize is refused for a desktop-hosted page.
var errDesktopViewport = errors.New("the desktop window sizes this browser; resize the app window instead")

type pageInfo struct {
	URL   string
	Title string
}

// pageHost is the rendering and input half of a browser session. The rod host
// runs a server-side Chromium; the desktop host drives the user's own Electron
// WebContentsView over the local control channel, so the Agent and the user act
// on the same native page instead of on screenshots.
type pageHost interface {
	Info(ctx context.Context) (pageInfo, error)
	History(ctx context.Context) (*proto.PageGetNavigationHistoryResult, error)
	FrameTree(ctx context.Context) (*proto.PageGetFrameTreeResult, error)
	Accessibility(ctx context.Context) (*proto.AccessibilityGetFullAXTreeResult, error)
	Metrics(ctx context.Context) (*proto.PageGetLayoutMetricsResult, error)
	Navigate(ctx context.Context, rawURL string) error
	Reload(ctx context.Context) error
	HistoryNavigate(ctx context.Context, delta int) error
	Wait(ctx context.Context) error
	Click(ctx context.Context, backendNodeID int64) error
	Fill(ctx context.Context, backendNodeID int64, text string) error
	Select(ctx context.Context, backendNodeID int64, text string) error
	Pointer(ctx context.Context, x, y float64) error
	InsertText(ctx context.Context, text string) error
	Key(ctx context.Context, name string) error
	Scroll(ctx context.Context, dx, dy float64) error
	SetViewport(ctx context.Context, width, height int) error
	Screenshot(ctx context.Context, full bool) ([]byte, error)
	SetInputLock(ctx context.Context, locked bool) error
	Close(ctx context.Context) error
}

// viewportReporter is implemented by hosts whose page size follows the user's
// window instead of an emulated viewport.
type viewportReporter interface {
	Viewport(ctx context.Context) (width, height int, err error)
}
