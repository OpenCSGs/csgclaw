package browser

import (
	"context"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"
)

// rodHost renders a session in a server-side Chromium launched by this service.
// It keeps the previous behaviour byte for byte; the desktop host only replaces
// where the pixels and the input events live.
type rodHost struct {
	page *rod.Page
}

func newRodHost(page *rod.Page) *rodHost {
	return &rodHost{page: page}
}

func (h *rodHost) Info(ctx context.Context) (pageInfo, error) {
	info, err := h.page.Context(ctx).Info()
	if err != nil {
		return pageInfo{}, err
	}
	return pageInfo{URL: info.URL, Title: info.Title}, nil
}

func (h *rodHost) History(ctx context.Context) (*proto.PageGetNavigationHistoryResult, error) {
	history, err := readDocument(ctx, h.page.Context(ctx).GetNavigationHistory)
	if err != nil {
		return nil, err
	}
	return history, nil
}

func (h *rodHost) FrameTree(ctx context.Context) (*proto.PageGetFrameTreeResult, error) {
	frame, err := readDocument(ctx, func() (*proto.PageGetFrameTreeResult, error) {
		return (proto.PageGetFrameTree{}).Call(h.page.Context(ctx))
	})
	if err != nil {
		return nil, err
	}
	return frame, nil
}

func (h *rodHost) Accessibility(ctx context.Context) (*proto.AccessibilityGetFullAXTreeResult, error) {
	return readDocument(ctx, func() (*proto.AccessibilityGetFullAXTreeResult, error) {
		return (proto.AccessibilityGetFullAXTree{}).Call(h.page.Context(ctx))
	})
}

func (h *rodHost) Metrics(ctx context.Context) (*proto.PageGetLayoutMetricsResult, error) {
	return readDocument(ctx, func() (*proto.PageGetLayoutMetricsResult, error) {
		return (proto.PageGetLayoutMetrics{}).Call(h.page.Context(ctx))
	})
}

func (h *rodHost) Navigate(ctx context.Context, rawURL string) error {
	page := h.page.Context(ctx)
	if err := page.Navigate(rawURL); err != nil {
		return err
	}
	return waitDocument(page)
}

func (h *rodHost) Reload(ctx context.Context) error {
	page := h.page.Context(ctx)
	if err := page.Reload(); err != nil {
		return err
	}
	return waitDocument(page)
}

func (h *rodHost) HistoryNavigate(ctx context.Context, delta int) error {
	return navigateHistory(h.page.Context(ctx), delta)
}

func (h *rodHost) Wait(ctx context.Context) error {
	return waitDocument(h.page.Context(ctx))
}

func (h *rodHost) element(ctx context.Context, backendNodeID int64) (*rod.Element, error) {
	element, err := h.page.Context(ctx).ElementFromNode(&proto.DOMNode{BackendNodeID: proto.DOMBackendNodeID(backendNodeID)})
	if err != nil {
		return nil, errStaleElement
	}
	return element, nil
}

func (h *rodHost) Click(ctx context.Context, backendNodeID int64) error {
	element, err := h.element(ctx, backendNodeID)
	if err != nil {
		return err
	}
	return element.Click(proto.InputMouseButtonLeft, 1)
}

func (h *rodHost) Fill(ctx context.Context, backendNodeID int64, text string) error {
	element, err := h.element(ctx, backendNodeID)
	if err != nil {
		return err
	}
	return fillElement(element, text)
}

func (h *rodHost) Select(ctx context.Context, backendNodeID int64, text string) error {
	element, err := h.element(ctx, backendNodeID)
	if err != nil {
		return err
	}
	return element.Select([]string{text}, true, rod.SelectorTypeText)
}

func (h *rodHost) Pointer(ctx context.Context, x, y float64) error {
	page := h.page.Context(ctx)
	if err := page.Mouse.MoveTo(proto.Point{X: x, Y: y}); err != nil {
		return err
	}
	return page.Mouse.Click(proto.InputMouseButtonLeft, 1)
}

func (h *rodHost) InsertText(ctx context.Context, text string) error {
	return h.page.Context(ctx).InsertText(text)
}

func (h *rodHost) Key(ctx context.Context, name string) error {
	key, ok := rodKeys[name]
	if !ok {
		return errUnsupportedKey
	}
	return h.page.Context(ctx).Keyboard.Type(key)
}

func (h *rodHost) Scroll(ctx context.Context, dx, dy float64) error {
	return h.page.Context(ctx).Mouse.Scroll(dx, dy, 1)
}

func (h *rodHost) SetViewport(ctx context.Context, width, height int) error {
	return h.page.Context(ctx).SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: width, Height: height, DeviceScaleFactor: 1})
}

func (h *rodHost) Screenshot(ctx context.Context, full bool) ([]byte, error) {
	page := h.page.Context(ctx)
	if !full {
		return page.Screenshot(false, &proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng})
	}
	metrics, err := h.Metrics(ctx)
	if err != nil {
		return nil, err
	}
	if metrics.CSSContentSize == nil {
		return nil, errNoContentSize
	}
	size := metrics.CSSContentSize
	captured, err := (proto.PageCaptureScreenshot{Format: proto.PageCaptureScreenshotFormatPng, FromSurface: true, CaptureBeyondViewport: true, Clip: &proto.PageViewport{X: size.X, Y: size.Y, Width: size.Width, Height: size.Height, Scale: 1}}).Call(page)
	if err != nil {
		return nil, err
	}
	if captured == nil {
		return nil, nil
	}
	return captured.Data, nil
}

func (h *rodHost) SetInputLock(context.Context, bool) error {
	// A server-side Chromium has no local user sending input events. The control
	// token is the only gate there.
	return nil
}

func (h *rodHost) Close(context.Context) error {
	return nil
}

var rodKeys = map[string]input.Key{
	"Enter": input.Enter, "Tab": input.Tab, "Escape": input.Escape, "Backspace": input.Backspace,
	"Delete": input.Delete, "ArrowDown": input.ArrowDown, "ArrowUp": input.ArrowUp, "ArrowLeft": input.ArrowLeft,
	"ArrowRight": input.ArrowRight, "Space": input.Space, "Home": input.Home, "End": input.End,
	"PageDown": input.PageDown, "PageUp": input.PageUp,
}
