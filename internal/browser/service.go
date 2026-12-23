// Package browser owns the Chromium sessions shared by Agents and the chat UI.
package browser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

const Width, Height = 1280, 800

var ErrNotFound = errors.New("browser session not found in this room")

type State struct {
	ID             string `json:"id"`
	RoomID         string `json:"room_id"`
	URL            string `json:"url"`
	Title          string `json:"title"`
	Revision       uint64 `json:"revision"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	UserControlled bool   `json:"user_controlled"`
	CanGoBack      bool   `json:"can_go_back"`
	CanGoForward   bool   `json:"can_go_forward"`
	// Host names where the page is rendered. "desktop" pages live in the app's
	// own view and are driven over CDP, so the chat UI must not poll frames.
	Host string `json:"host"`
}

type Command struct {
	Action        string  `json:"action"`
	URL           string  `json:"url,omitempty"`
	Ref           string  `json:"ref,omitempty"`
	Text          string  `json:"text,omitempty"`
	Key           string  `json:"key,omitempty"`
	X             float64 `json:"x,omitempty"`
	Y             float64 `json:"y,omitempty"`
	FrameRevision uint64  `json:"-"`
	FullPage      bool    `json:"full_page,omitempty"`
	Width         int     `json:"width,omitempty"`
	Height        int     `json:"height,omitempty"`
}

type Snapshot struct {
	State
	Content       string  `json:"content"`
	ScrollX       int     `json:"scroll_x"`
	ScrollY       int     `json:"scroll_y"`
	ContentHeight float64 `json:"content_height"`
}

type session struct {
	gate              chan struct{}
	host              pageHost
	context           *rod.Browser
	state             State                             // guarded by Service.mu
	refs              map[string]proto.DOMBackendNodeID // guarded by gate
	lastUsed          time.Time
	loaderID          proto.NetworkLoaderID
	controlToken      string
	controlUntil      time.Time
	controlFrameReady bool
	controlRevision   uint64
	controlChanged    time.Time
	hostLocked        bool
	dragTimer         *time.Timer // guarded by gate
	casting           bool        // guarded by Service.mu
}

type Service struct {
	mu          sync.Mutex
	launchMu    sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	browser     *rod.Browser
	stopBrowser func()
	egress      *egressProxy
	policy      *egressPolicy
	desktop     *desktopClient
	sessions    map[string]*session
	closedRooms map[string]bool
	closed      bool
	reapOnce    sync.Once
}

func New() *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{ctx: ctx, cancel: cancel, sessions: map[string]*session{}, closedRooms: map[string]bool{}, policy: newEgressPolicy(allowPrivateNetworkFromEnv())}
	s.desktop = newDesktopClient()
	return s
}

// Chromium is launched only when the first page is requested, with a disposable
// profile. Each session has its own incognito context, never the user's profile.
func (s *Service) start(ctx context.Context) (*rod.Browser, error) {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.ctx.Err() != nil {
		return nil, errors.New("browser service is closed")
	}
	s.reapOnce.Do(func() { go s.reap() })
	if s.browser != nil {
		if _, err := (proto.BrowserGetVersion{}).Call(s.browser.Context(ctx)); err == nil {
			return s.browser, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A crashed Chromium cannot preserve its incognito sessions. Drop their
		// stale inventory and allow the next browser_open to recover.
		s.stopBrowser()
		s.egress.Close()
		s.browser, s.stopBrowser, s.egress = nil, nil, nil
		s.mu.Lock()
		for id, session := range s.sessions {
			if session.state.Host == "server" {
				delete(s.sessions, id)
			}
		}
		s.mu.Unlock()
	}
	bin := os.Getenv("CSGCLAW_BROWSER_BIN")
	if bin == "" {
		bin, _ = launcher.LookPath()
	}
	if bin == "" {
		return nil, errors.New("Chromium is unavailable; install Chrome, Edge or Chromium, or set CSGCLAW_BROWSER_BIN to its executable and restart CSGClaw")
	}
	// Keep navigation from freezing a controlled document in Chromium's
	// back/forward cache while its DevTools session still owns input events.
	proxy := s.egress
	createdProxy := false
	if proxy == nil {
		var err error
		proxy, err = newEgressProxy(s.ctx, s.policy)
		if err != nil {
			return nil, fmt.Errorf("start browser egress proxy: %w", err)
		}
		createdProxy = true
	}
	l := launcher.New().Bin(bin).Headless(true).Proxy(proxy.URL()).Set("disable-back-forward-cache").Set("proxy-bypass-list", "<-loopback>").Set("disable-quic").Set("force-webrtc-ip-handling-policy", "disable_non_proxied_udp")
	control, stopBrowser, err := launchChromium(ctx, l)
	if err != nil {
		if createdProxy {
			proxy.Close()
		}
		return nil, fmt.Errorf("start Chromium: %w", err)
	}
	b := rod.New().ControlURL(control).Context(s.ctx).NoDefaultDevice()
	if err = b.Connect(); err != nil {
		stopBrowser()
		if createdProxy {
			proxy.Close()
		}
		return nil, fmt.Errorf("connect Chromium: %w", err)
	}
	s.stopBrowser, s.browser, s.egress = stopBrowser, b, proxy
	return b, nil
}

func (s *Service) ensureEgressProxy() (*egressProxy, error) {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.ctx.Err() != nil {
		return nil, errors.New("browser service is closed")
	}
	if s.egress != nil {
		return s.egress, nil
	}
	proxy, err := newEgressProxy(s.ctx, s.policy)
	if err != nil {
		return nil, fmt.Errorf("start browser egress proxy: %w", err)
	}
	s.egress = proxy
	return proxy, nil
}

func validURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", errors.New("a valid http or https URL without embedded credentials is required")
	}
	return u.String(), nil
}

func (s *Service) Open(ctx context.Context, roomID, rawURL string) (State, error) {
	return s.open(ctx, roomID, rawURL, nil)
}

// OpenForUser reserves control before releasing the new session's gate.
// A Web client always needs a server-rendered page, even on a desktop backend.
func (s *Service) OpenForUser(ctx context.Context, roomID, rawURL string) (UserControl, error) {
	var control UserControl
	state, err := s.open(ctx, roomID, rawURL, &control)
	if err != nil {
		return UserControl{}, err
	}
	control.Session = state
	return control, nil
}

func (s *Service) open(ctx context.Context, roomID, rawURL string, manual *UserControl) (State, error) {
	if strings.TrimSpace(roomID) == "" {
		return State{}, errors.New("room_id is required")
	}
	u, err := validURL(rawURL)
	if err != nil {
		return State{}, err
	}
	if err = s.policy.checkURL(ctx, u); err != nil {
		return State{}, err
	}
	if manual == nil && s.desktop != nil {
		return s.openDesktop(ctx, roomID, u)
	}
	b, err := s.start(ctx)
	if err != nil {
		return State{}, err
	}
	s.mu.Lock()
	if s.closed || s.closedRooms[roomID] {
		s.mu.Unlock()
		return State{}, errors.New("browser service is closed")
	}
	if len(s.sessions) >= 32 {
		s.mu.Unlock()
		return State{}, errors.New("browser session limit reached; close an existing browser first")
	}
	// Reserve a slot before creating Chromium resources.
	id, e, err := s.reserveLocked(roomID, u)
	if err != nil {
		s.mu.Unlock()
		return State{}, err
	}
	e.state.Host = "server"
	s.mu.Unlock()
	incognito, err := b.Context(ctx).Incognito()
	if err == nil {
		e.context = incognito.Context(s.ctx)
		// Rod binds a page's event stream and input devices to its creation
		// context. Do not bind them to the short-lived MCP/HTTP request.
		var page *rod.Page
		page, err = e.context.Page(proto.TargetCreateTarget{})
		if err == nil {
			e.host = &rodHost{page: page}
		}
	}
	if err == nil {
		err = e.host.SetViewport(ctx, Width, Height)
	}
	if err == nil {
		err = e.host.Navigate(ctx, u)
	}
	if err == nil && manual != nil {
		s.mu.Lock()
		manual.Token, err = e.grantControlLocked()
		s.mu.Unlock()
	}
	if err == nil {
		err = s.update(ctx, e)
	}
	s.mu.Lock()
	if s.closedRooms[roomID] {
		err = ErrNotFound
	}
	s.mu.Unlock()
	<-e.gate
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		defer cancel()
		_ = s.CloseSession(cleanupCtx, roomID, id)
		return State{}, err
	}
	s.mu.Lock()
	state := s.stateLocked(e)
	s.mu.Unlock()
	return state, nil
}

// openDesktop creates a session whose page lives in the desktop app. It never
// launches Chromium here: the app owns the view and answers CDP calls.
func (s *Service) openDesktop(ctx context.Context, roomID, u string) (State, error) {
	s.reapOnce.Do(func() { go s.reap() })
	if err := s.desktop.health(ctx); err != nil {
		return State{}, fmt.Errorf("open the browser inside the desktop app: %w", err)
	}
	proxy, err := s.ensureEgressProxy()
	if err != nil {
		return State{}, err
	}
	s.mu.Lock()
	if s.closed || s.closedRooms[roomID] {
		s.mu.Unlock()
		return State{}, errors.New("browser service is closed")
	}
	if len(s.sessions) >= 32 {
		s.mu.Unlock()
		return State{}, errors.New("browser session limit reached; close an existing browser first")
	}
	id, e, err := s.reserveLocked(roomID, u)
	if err != nil {
		s.mu.Unlock()
		return State{}, err
	}
	e.state.Host = "desktop"
	e.host = newDesktopHost(s.desktop, id, proxy.URL())
	s.mu.Unlock()
	s.syncHostLock(ctx, e)
	err = e.host.Navigate(ctx, u)
	if err == nil {
		err = s.update(ctx, e)
	}
	s.mu.Lock()
	if s.closedRooms[roomID] {
		err = ErrNotFound
	}
	s.mu.Unlock()
	<-e.gate
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		defer cancel()
		_ = s.CloseSession(cleanupCtx, roomID, id)
		return State{}, err
	}
	s.mu.Lock()
	state := s.stateLocked(e)
	s.mu.Unlock()
	return state, nil
}

// reserveLocked registers a session and returns the gate already held.
func (s *Service) reserveLocked(roomID, u string) (string, *session, error) {
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return "", nil, err
	}
	id := hex.EncodeToString(idBytes)
	e := &session{gate: make(chan struct{}, 1), state: State{ID: id, RoomID: roomID, URL: u, Width: Width, Height: Height}, lastUsed: time.Now()}
	e.gate <- struct{}{}
	s.sessions[id] = e
	return id, e, nil
}

func (s *Service) acquire(ctx context.Context, room, id string) (*session, func(), error) {
	return s.lockSession(ctx, room, id, true)
}

func (s *Service) lockSession(ctx context.Context, room, id string, touch bool) (*session, func(), error) {
	s.mu.Lock()
	e := s.sessions[id]
	if e == nil || e.state.RoomID != room || s.closed {
		s.mu.Unlock()
		return nil, nil, ErrNotFound
	}
	s.mu.Unlock()
	select {
	case e.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	s.mu.Lock()
	if s.sessions[id] != e {
		s.mu.Unlock()
		<-e.gate
		return nil, nil, ErrNotFound
	}
	if touch {
		e.lastUsed = time.Now()
	}
	s.mu.Unlock()
	return e, func() { <-e.gate }, nil
}

func (s *Service) List(room string) []State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []State{}
	if s.closed || s.closedRooms[room] {
		return out
	}
	for _, e := range s.sessions {
		if e.state.RoomID == room && e.state.Revision > 0 {
			out = append(out, s.stateLocked(e))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Service) update(ctx context.Context, e *session) error {
	info, err := e.host.Info(ctx)
	if err != nil {
		return fmt.Errorf("read browser page information: %w", err)
	}
	history, err := e.host.History(ctx)
	if err != nil {
		return fmt.Errorf("read browser navigation history: %w", err)
	}
	frame, err := e.host.FrameTree(ctx)
	if err != nil {
		return fmt.Errorf("read browser document identity: %w", err)
	}
	if frame.FrameTree == nil || frame.FrameTree.Frame == nil {
		return errors.New("browser main document is unavailable")
	}
	loaderID := frame.FrameTree.Frame.LoaderID
	// A desktop view is sized by its window. Report the real viewport instead of
	// the nominal emulation size so Agents and users see one truthful geometry.
	var width, height int
	if reporter, ok := e.host.(viewportReporter); ok {
		if w, h, viewportErr := reporter.Viewport(ctx); viewportErr == nil && w > 0 && h > 0 {
			width, height = w, h
		}
	}
	s.mu.Lock()
	// A reload can replace the main document without changing its URL or title.
	// Bind input to that document as well as its viewport and scroll position.
	if e.loaderID != loaderID || e.state.URL != info.URL {
		e.loaderID = loaderID
		e.invalidateFrame()
	}
	if width > 0 && height > 0 && (e.state.Width != width || e.state.Height != height) {
		e.state.Width, e.state.Height = width, height
		e.invalidateFrame()
	}
	back := history.CurrentIndex > 0 && !(e.state.Host == "desktop" && history.CurrentIndex == 1 && len(history.Entries) > 0 && history.Entries[0].URL == "about:blank")
	forward := history.CurrentIndex+1 < len(history.Entries)
	if e.state.URL != info.URL || e.state.Title != info.Title || e.state.CanGoBack != back || e.state.CanGoForward != forward || e.state.Revision == 0 {
		e.state.URL, e.state.Title = info.URL, info.Title
		e.state.CanGoBack, e.state.CanGoForward = back, forward
		e.state.Revision++
	}
	s.mu.Unlock()
	// Control expires silently; re-establish the page-level lock on every read so
	// an idle takeover cannot leave the desktop view accepting user input.
	s.syncHostLock(ctx, e)
	return nil
}

func (s *Service) Snapshot(ctx context.Context, room, id string) (Snapshot, error) {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return Snapshot{}, err
	}
	defer release()
	if err = s.update(ctx, e); err != nil {
		return Snapshot{}, err
	}
	tree, err := e.host.Accessibility(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	metrics, err := e.host.Metrics(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if metrics.CSSLayoutViewport == nil || metrics.CSSContentSize == nil {
		return Snapshot{}, errors.New("browser viewport metrics are unavailable")
	}
	refs := map[string]proto.DOMBackendNodeID{}
	var content strings.Builder
	for _, n := range tree.Nodes {
		if n.Ignored || n.Role == nil {
			continue
		}
		role := n.Role.Value.Str()
		if role == "InlineTextBox" {
			continue
		}
		name := ""
		if n.Name != nil {
			name = n.Name.Value.Str()
		}
		if role == "generic" && name == "" {
			continue
		}
		ref := ""
		if n.BackendDOMNodeID != 0 {
			ref = "e" + strconv.Itoa(int(n.BackendDOMNodeID))
			refs[ref] = n.BackendDOMNodeID
		}
		fmt.Fprintf(&content, "[%s] %s %s", ref, role, strconv.Quote(truncate(name, 2000)))
		if n.Value != nil {
			fmt.Fprintf(&content, " value=%s", strconv.Quote(truncate(n.Value.Value.Str(), 2000)))
		}
		for _, property := range n.Properties {
			switch property.Name {
			case proto.AccessibilityAXPropertyNameChecked, proto.AccessibilityAXPropertyNameSelected, proto.AccessibilityAXPropertyNameExpanded, proto.AccessibilityAXPropertyNameDisabled, proto.AccessibilityAXPropertyNameRequired:
				if property.Value != nil {
					fmt.Fprintf(&content, " %s=%s", property.Name, property.Value.Value.JSON("", ""))
				}
			}
		}
		content.WriteByte('\n')
		if content.Len() >= 48000 {
			content.WriteString("[snapshot truncated]\n")
			break
		}
	}
	e.refs = refs
	s.mu.Lock()
	state := s.stateLocked(e)
	s.mu.Unlock()
	return Snapshot{State: state, Content: content.String(), ScrollX: metrics.CSSLayoutViewport.PageX, ScrollY: metrics.CSSLayoutViewport.PageY, ContentHeight: metrics.CSSContentSize.Height}, nil
}

func truncate(text string, max int) string {
	if len(text) <= max {
		return text
	}
	text = text[:max]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

func (s *Service) Run(ctx context.Context, room, id string, c Command) (State, error) {
	return s.run(ctx, room, id, c, "", false)
}

func (s *Service) run(ctx context.Context, room, id string, c Command, token string, user bool) (State, error) {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return State{}, err
	}
	defer release()
	if err = s.checkControl(e, token, user && c.Action != "resize"); err != nil {
		if user {
			s.syncHostLock(ctx, e)
		}
		return State{}, err
	}

	drag := c.Action == "pointer_down" || c.Action == "pointer_move" || c.Action == "pointer_up"
	if drag && !user {
		return State{}, ErrControlRequired
	}
	if !drag && e.dragTimer != nil {
		if err = e.endDrag(ctx); err != nil {
			return State{}, err
		}
	}
	if drag {
		defer func() {
			if err != nil {
				_ = e.endDrag(ctx)
			}
		}()
	}
	if err = e.host.Wait(ctx); err != nil {
		return State{}, err
	}
	if user && c.Action != "resize" {
		if err = s.update(ctx, e); err != nil {
			return State{}, err
		}
	}
	if user && c.Action != "resize" && s.requiresControlFrame(e, c) {
		s.mu.Lock()
		ready := e.controlFrameReady && c.FrameRevision == e.controlRevision
		s.mu.Unlock()
		if !ready {
			_ = e.endDrag(ctx)
			return State{}, ErrControlRequired
		}
	}
	var node proto.DOMBackendNodeID
	if c.Action == "click" || c.Action == "fill" || c.Action == "select" {
		ref, ok := e.refs[c.Ref]
		if !ok {
			return State{}, errors.New("unknown element ref; call browser_snapshot first")
		}
		node = ref
	}
	switch c.Action {
	case "navigate":
		var u string
		u, err = validURL(c.URL)
		if err == nil {
			err = s.policy.checkURL(ctx, u)
			if err == nil {
				err = e.host.Navigate(ctx, u)
			}
		}
	case "back":
		err = e.host.HistoryNavigate(ctx, -1)
	case "forward":
		err = e.host.HistoryNavigate(ctx, 1)
	case "reload":
		err = e.host.Reload(ctx)
	case "click":
		err = e.host.Click(ctx, int64(node))
	case "fill":
		err = e.host.Fill(ctx, int64(node), c.Text)
	case "select":
		err = e.host.Select(ctx, int64(node), c.Text)
	case "pointer", "pointer_down", "pointer_move", "pointer_up":
		s.mu.Lock()
		width, height := e.state.Width, e.state.Height
		s.mu.Unlock()
		if c.X < 0 || c.Y < 0 || c.X >= float64(width) || c.Y >= float64(height) {
			_ = e.endDrag(ctx)
			return State{}, errors.New("pointer outside viewport")
		}
		if drag {
			err = s.drag(ctx, e, c)
		} else {
			err = e.host.Pointer(ctx, c.X, c.Y)
		}
	case "type":
		err = e.host.InsertText(ctx, c.Text)
	case "key":
		err = e.host.Key(ctx, c.Key)
	case "scroll":
		if c.X < -10000 || c.X > 10000 || c.Y < -10000 || c.Y > 10000 {
			return State{}, errors.New("scroll distance exceeds limit")
		}
		err = e.host.Scroll(ctx, c.X, c.Y)
		if err == nil && user {
			s.mu.Lock()
			e.invalidateFrame()
			s.mu.Unlock()
		}
	case "resize":
		if c.Width < 320 || c.Width > 1920 || c.Height < 200 || c.Height > 1440 {
			return State{}, errors.New("viewport must be between 320x200 and 1920x1440")
		}
		err = e.host.SetViewport(ctx, c.Width, c.Height)
		if err == nil {
			s.mu.Lock()
			e.state.Width, e.state.Height = c.Width, c.Height
			e.invalidateFrame()
			s.mu.Unlock()
		}
	default:
		return State{}, errors.New("unsupported browser action")
	}
	if err != nil {
		return State{}, err
	}
	if err = s.update(ctx, e); err != nil {
		return State{}, err
	}
	s.mu.Lock()
	state := s.stateLocked(e)
	s.mu.Unlock()
	return state, nil
}

func (s *Service) Screenshot(ctx context.Context, room, id string, full bool) ([]byte, error) {
	frame, err := s.capture(ctx, room, id, full, "")
	return frame.Data, err
}

type Frame struct {
	Data     []byte
	Revision uint64
}

func (s *Service) capture(ctx context.Context, room, id string, full bool, token string) (Frame, error) {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return Frame{}, err
	}
	defer release()
	if token != "" {
		if err = s.checkControl(e, token, true); err != nil {
			return Frame{}, err
		}
	}
	if err = s.update(ctx, e); err != nil {
		return Frame{}, err
	}
	data, err := e.host.Screenshot(ctx, full)
	if err == nil && token != "" {
		s.mu.Lock()
		e.controlFrameReady = true
		s.mu.Unlock()
	}
	s.mu.Lock()
	revision := e.controlRevision
	s.mu.Unlock()
	return Frame{Data: data, Revision: revision}, err
}

func (s *Service) CloseSession(ctx context.Context, room, id string) error {
	return s.closeSession(ctx, room, id, time.Time{})
}

func (s *Service) closeSession(ctx context.Context, room, id string, idleBefore time.Time) error {
	return s.closeSessionWithControl(ctx, room, id, idleBefore, false)
}

func (s *Service) closeSessionWithControl(ctx context.Context, room, id string, idleBefore time.Time, agent bool) error {
	e, release, err := s.lockSession(ctx, room, id, false)
	if err != nil {
		return err
	}
	defer release()
	if agent {
		if err = s.checkControl(e, "", false); err != nil {
			return err
		}
	}
	s.mu.Lock()
	if !idleBefore.IsZero() && !e.lastUsed.Before(idleBefore) {
		s.mu.Unlock()
		return nil
	}
	delete(s.sessions, id)
	s.mu.Unlock()
	cleanupCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if e.dragTimer != nil {
		if dragErr := e.endDrag(cleanupCtx); err == nil {
			err = dragErr
		}
	}
	if e.host != nil {
		if closeErr := e.host.Close(cleanupCtx); err == nil {
			err = closeErr
		}
	}
	if e.context != nil {
		if closeErr := e.context.Context(cleanupCtx).Close(); err == nil {
			err = closeErr
		}
	}
	return err
}

func (s *Service) CloseRoom(ctx context.Context, room string) {
	s.mu.Lock()
	s.closedRooms[room] = true
	var sessions []State
	for _, e := range s.sessions {
		if e.state.RoomID == room {
			sessions = append(sessions, e.state)
		}
	}
	s.mu.Unlock()
	for _, state := range sessions {
		_ = s.CloseSession(ctx, room, state.ID)
	}
}

func (s *Service) reap() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			idleBefore := time.Now().Add(-30 * time.Minute)
			s.mu.Lock()
			var expired []State
			for _, e := range s.sessions {
				if e.lastUsed.Before(idleBefore) {
					expired = append(expired, e.state)
				}
			}
			s.mu.Unlock()
			for _, state := range expired {
				ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
				_ = s.closeSession(ctx, state.RoomID, state.ID, idleBefore)
				cancel()
			}
		}
	}
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	var hosted []pageHost
	for _, e := range s.sessions {
		if e.host != nil {
			hosted = append(hosted, e.host)
		}
	}
	s.mu.Unlock()
	// Desktop views belong to the app process; tell it to release them. Rod
	// pages die with their Chromium below.
	if s.desktop != nil {
		for _, host := range hosted {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = host.Close(ctx)
			cancel()
		}
	}
	s.cancel()
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.stopBrowser != nil {
		s.stopBrowser()
	}
	if s.egress != nil {
		s.egress.Close()
	}
}
