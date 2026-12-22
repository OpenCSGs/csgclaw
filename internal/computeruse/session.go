package computeruse

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image/png"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrBusy         = errors.New("desktop is already shared; stop the active share first")
	ErrInactive     = errors.New("share the desktop from the Web UI first")
	ErrHandoff      = errors.New("desktop sharing is ending; wait for new approval")
	ErrShareChanged = errors.New("desktop sharing changed; reopen the current share explicitly")
	ErrScope        = errors.New("this action is outside the shared window")
	ErrFrame        = errors.New("desktop frame is stale; capture a fresh screenshot")
)

const shareIdle = 10 * time.Minute

type State struct {
	WindowKey   string `json:"-"`
	Agent       string `json:"-"`
	AgentName   string `json:"agent_name,omitempty"`
	Saved       bool   `json:"saved_permission,omitempty"`
	Operating   bool   `json:"operating,omitempty"`
	IdleWarning bool   `json:"idle_warning,omitempty"`
	Owner       string `json:"-"`
	Input       *bool  `json:"input_allowed,omitempty"`
	ShareID     string `json:"share_id,omitempty"`
	Shared      bool   `json:"shared"`
	ExpiresAt   int64  `json:"expires_at"`
	WindowID    uint32 `json:"window_id,omitempty"`
	App         string `json:"app,omitempty"`
}

type Session struct {
	windowKey               string
	changed                 func(string)
	notifiedIdle            bool
	lastAgent               string
	saved                   bool
	owner                   string
	inputEpoch              uint64
	frameControls           int
	shareDone               chan struct{}
	recording               *recording
	frameIdentity           string
	driver                  Driver
	sharedWindow            uint32
	windowBinding           string
	windowIdentity          string
	mu                      sync.Mutex
	activeRoom              atomic.Pointer[string]
	room                    string
	shareID                 string
	cleanupTimer            *time.Timer
	turnActive              func() bool
	closed                  bool
	sharedUntil             time.Time
	transition              atomic.Int32
	epoch                   atomic.Uint64
	frameObservers          map[string]struct{}
	frameNative             bool
	frameDigest             [sha256.Size]byte
	frameRevision           uint64
	frameWindow             uint32
	frameBounds             [4]int
	frameWidth, frameHeight int
	nextRevision            uint64
	preview                 AgentPreview
	running                 atomic.Pointer[runningAction]
	failures                driverFailures
	progress                observationProgress
	sharedApp               string
}

func New(driver Driver) *Session { return NewWithEvents(driver, nil) }

// The callback must not block or reenter Session. Events carry no desktop data.
func NewWithEvents(driver Driver, changed func(string)) *Session {
	return &Session{driver: driver, changed: changed}
}
func (s *Session) notify() {
	if s.changed != nil && s.room != "" {
		s.changed(s.room)
	}
}

func (s *Session) expire() {
	now := time.Now()
	if s.room != "" && (!now.Before(s.sharedUntil) || (s.turnActive != nil && !s.turnActive())) {
		s.revoke()
	}
}

// BindTurn shortens an existing share to the issuing turn. The callback
// may run concurrently for previews. It must be thread-safe and must not re-enter this session.
func (s *Session) BindTurn(room, share string, active func() bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if share == "" || s.shareID != share || s.room != room {
		return ErrShareChanged
	}
	if s.turnActive != nil || active == nil {
		return nil
	}
	if !active() {
		s.revoke()
		return ErrInactive
	}
	s.turnActive = active
	s.cleanupAfter(time.Second)
	return nil
}

func (s *Session) cleanupAfter(delay time.Duration) {
	if s.cleanupTimer != nil {
		s.cleanupTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cleanupTimer == timer {
			if s.room != "" && time.Now().Before(s.sharedUntil) && (s.turnActive == nil || s.turnActive()) {
				left := time.Until(s.sharedUntil)
				delay := left
				if left > time.Minute {
					delay = left - time.Minute
				} else if !s.notifiedIdle {
					s.notifiedIdle = true
					s.notify()
				}
				if s.turnActive != nil {
					delay = min(time.Second, delay)
				}
				s.cleanupAfter(delay)
				return
			}
			s.revoke()
		}
	})
	s.cleanupTimer = timer
}

func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.revoke()
}

func (s *Session) revoke() {
	s.notify()
	s.notifiedIdle = false
	if s.shareDone != nil {
		close(s.shareDone)
		s.shareDone = nil
	}
	s.recording.stop()
	s.recording = nil
	s.owner, s.lastAgent, s.saved = "", "", false
	s.windowKey = ""
	s.turnActive = nil
	if s.cleanupTimer != nil {
		s.cleanupTimer.Stop()
		s.cleanupTimer = nil
	}
	if driver, ok := s.driver.(interface{ Close() error }); ok {
		_ = driver.Close()
	}
	s.invalidateObservation()
	s.activeRoom.Store(nil)
	s.room, s.windowBinding, s.windowIdentity, s.shareID, s.sharedWindow = "", "", "", "", 0
}

func (s *Session) invalidateObservation() {
	s.preview = AgentPreview{}
	s.frameIdentity = ""
	s.progress = observationProgress{}
	s.sharedApp = ""
	s.failures = driverFailures{}
	s.epoch.Add(1)
	clear(s.frameObservers)
	s.frameRevision = 0
}

// SharingRoom skips unrelated rooms without waiting on driver IPC.
// Always recheck the actual grant under mu before using it.
func (s *Session) SharingRoom(room string) bool {
	active := s.activeRoom.Load()
	return active != nil && *active == room
}

func (s *Session) State(room string) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	return s.stateLocked(room)
}

// DisplayState can report an in-flight action without waiting on the driver.
// Only the operator UI uses this snapshot. Authorization always uses State.
func (s *Session) DisplayState(room string) State {
	if a := s.running.Load(); a != nil && room != "" && a.room == room {
		if !time.Now().Before(a.until) || (a.turnActive != nil && !a.turnActive()) {
			return State{}
		}
		state := a.state
		state.Operating = true
		state.IdleWarning = false
		return state
	}
	return s.State(room)
}

func (s *Session) stateLocked(room string) State {
	if room == "" || s.room != room {
		return State{}
	}
	var input *bool
	if d, ok := s.driver.(*CuaDriver); ok {
		input = d.input
	}
	return State{
		WindowKey: s.windowKey, Owner: s.owner, Agent: s.lastAgent, Saved: s.saved, IdleWarning: time.Until(s.sharedUntil) <= time.Minute,
		Input: input, Shared: true, ExpiresAt: s.sharedUntil.UnixMilli(), WindowID: s.sharedWindow, App: s.sharedApp, ShareID: s.shareID,
	}
}

func (s *Session) ListWindows(ctx context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrInactive
	}
	s.expire()
	if s.room == "" {
		s.cleanupAfter(time.Minute)
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	return s.driver.Execute(ctx, Command{Action: "list_windows", windowSelection: hex.EncodeToString(nonce[:])})
}

func (s *Session) Share(ctx context.Context, room string, windowID uint32) error {
	_, err := s.ShareSelected(ctx, room, windowID, "")
	return err
}

// ShareSelected verifies the operator's selection and returns the ID of the
// share established under the session lock.
func (s *Session) ShareSelected(ctx context.Context, room string, windowID uint32, selection string) (string, error) {
	return s.ShareGrant(ctx, room, windowID, selection, &Grant{})
}

func (s *Session) ShareGrant(ctx context.Context, room string, windowID uint32, selection string, g *Grant) (string, error) {
	if g == nil || (g.Remember && (windowID == 0 || selection == "" || g.Agent == "")) {
		return "", ErrScope
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrInactive
	}
	s.expire()
	if s.room != "" {
		if s.room == room && s.sharedWindow == windowID && s.owner == g.Agent && !g.Remember && g.ExpectedApp == "" {
			return s.shareID, nil
		}
		return "", ErrBusy
	}
	var generation [16]byte
	if _, err := rand.Read(generation[:]); err != nil {
		return "", err
	}
	expectedKey := g.WindowKey
	var app string
	cmd := Command{Action: "screenshot"}
	if windowID != 0 {
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", err
		}
		g.verified = false
		cmd = Command{Action: "bind_window", grant: g, appName: &app, WindowID: windowID, windowBinding: hex.EncodeToString(nonce[:]), windowSelection: selection}
	}
	data, err := s.driver.Execute(ctx, cmd)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if s.room == "" && s.cleanupTimer == nil {
			s.revoke()
		}
		return "", err
	}
	s.invalidateObservation()
	if g.Remember && (!g.verified || g.Application == "" || app == "" || len(data) == 0) {
		s.revoke()
		return "", ErrScope
	}
	if g.ExpectedApp != "" && (g.ExpectedApp != app || expectedKey != "" && expectedKey != g.WindowKey) {
		s.revoke()
		return "", ErrScope
	}
	s.windowKey = g.WindowKey
	s.owner, s.lastAgent, s.saved = g.Agent, g.Agent, g.Remember
	s.shareDone = make(chan struct{})
	s.room, s.shareID = room, hex.EncodeToString(generation[:])
	s.activeRoom.Store(&room)
	s.sharedWindow, s.windowBinding, s.windowIdentity = windowID, cmd.windowBinding, ""
	if windowID != 0 {
		s.sharedApp = app
		s.windowIdentity = strings.TrimSpace(string(data))
	}
	s.sharedUntil = time.Now().Add(shareIdle)
	s.cleanupAfter(shareIdle - time.Minute)
	s.notify()
	return s.shareID, nil
}

func (s *Session) Stop(room, expectedShare string) error {
	s.transition.Add(1)
	defer s.transition.Add(-1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if expectedShare != "" && (s.room != room || s.shareID != expectedShare) {
		return ErrShareChanged
	}
	if s.room == room {
		s.revoke()
	}
	return nil
}

type frameReference struct {
	digest           [sha256.Size]byte
	identity         string
	native, reusable bool
}

type Result struct {
	MatchedWindow uint32
	Elements      []Element
	before        *frameReference
	ScreenChanged *bool
	Width, Height int
	Unchanged     bool
	Effect        string
	Hint          string
	Data          []byte
	FrameRevision uint64
}

// FollowUpCapture preserves the input frame's scale and scope. The caller must
// reauthorize this new observation against the same share.
func (r Result) FollowUpCapture(input Command) Command {
	cmd := Command{Action: "screenshot", WindowID: input.WindowID, ExpectedShare: input.ExpectedShare, previous: r.before}
	if r.before != nil {
		cmd.NativeResolution = r.before.native
	}
	return cmd
}

// Execute serializes desktop work. Stopping sharing drains the active operation and
// rejects requests still waiting for the previous share.
func (s *Session) Execute(ctx context.Context, room, agentID string, cmd Command) (Result, error) {
	return s.ExecuteAuthorized(ctx, room, agentID, cmd, nil)
}

// ExecuteAuthorized rechecks caller permissions after reaching the front of the
// desktop queue. authorize must not call back into the session.
func (s *Session) ExecuteAuthorized(ctx context.Context, room, agentID string, cmd Command, authorize func() error) (Result, error) {
	epoch := s.epoch.Load()
	if s.transition.Load() != 0 {
		return Result{}, ErrHandoff
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transition.Load() != 0 || epoch != s.epoch.Load() {
		return Result{}, ErrHandoff
	}
	s.expire()
	if s.room != room {
		return Result{}, ErrInactive
	}
	if s.owner != "" && agentID != s.owner {
		return Result{}, ErrScope
	}
	if cmd.ExpectedShare != "" && s.shareID != cmd.ExpectedShare {
		return Result{}, ErrShareChanged
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if cmd.plan != nil && cmd.plan.epoch != s.inputEpoch {
		return Result{}, ErrFrame
	}
	if cmd.Action == "bind_window" {
		return Result{}, ErrScope
	}
	if s.sharedWindow != 0 {
		switch cmd.Action {
		case "screenshot", "click", "double_click", "type", "move", "drag", "key", "scroll", "activate_window":
			if cmd.Foreground || cmd.WindowID != s.sharedWindow {
				return Result{}, ErrScope
			}
		default:
			return Result{}, ErrScope
		}
		cmd.windowBinding, cmd.windowIdentity = s.windowBinding, s.windowIdentity
	}
	if err := cmd.Validate(); err != nil {
		return Result{}, err
	}

	if agentID == "" {
		return Result{}, ErrScope
	}
	_, observed := s.frameObservers[agentID]
	if cmd.Action != "screenshot" && cmd.Action != "list_windows" && !observed {
		return Result{}, ErrFrame
	}
	switch {
	case cmd.RequiresFrameRevision():
		if cmd.Ref > s.frameControls {
			return Result{}, ErrFrame
		}
		if s.frameRevision == 0 || cmd.FrameRevision != s.frameRevision || cmd.WindowID != s.frameWindow {
			return Result{}, ErrFrame
		}
		if err := cmd.resolvePoint(s.frameWidth, s.frameHeight); err != nil {
			return Result{}, err
		}
		if cmd.WindowID != 0 {
			bounds := s.frameBounds
			cmd.windowBounds = &bounds
		}
	case cmd.Action == "key" || cmd.Action == "type" || cmd.Action == "scroll" || cmd.Action == "window_next" || cmd.Action == "window_previous" || cmd.Action == "clipboard_read" || cmd.Action == "clipboard_write":
		if s.frameWindow != 0 {
			return Result{}, errors.New("capture the full desktop before using global input or clipboard actions")
		}
	}
	if authorize != nil {
		if err := authorize(); err != nil {
			return Result{}, err
		}
	}
	if s.failures.matches(agentID, cmd) && s.failures.count >= 3 && time.Now().Before(s.failures.until) {
		s.recordPreview(cmd, Result{}, "paused")
		return Result{}, errors.New("desktop action failed repeatedly; stop retrying and ask the user to check permissions or the target window")
	}
	var before *frameReference
	if cmd.Action != "screenshot" && cmd.Action != "clipboard_read" && cmd.Action != "list_windows" {
		s.inputEpoch++
		if cmd.plan != nil {
			cmd.plan.epoch = s.inputEpoch
		}
		if observed && s.frameRevision != 0 && s.frameWindow == cmd.WindowID {
			before = &frameReference{s.frameDigest, s.frameIdentity, s.frameNative, cmd.FrameRevision == s.frameRevision && s.frameControls == 0}
		}
		s.frameRevision = 0
		clear(s.frameObservers)
		if observed {
			// The caller can continue global keyboard input, but other Agents
			// must observe the desktop again after a mutation.
			s.frameObservers[agentID] = struct{}{}
		}
	}
	agentChanged := s.lastAgent != agentID
	s.lastAgent = agentID
	s.running.Store(&runningAction{
		state: s.stateLocked(room),
		room:  room, share: s.shareID, until: s.sharedUntil, turnActive: s.turnActive,
		preview: s.preview,
		action:  PreviewAction{Action: cmd.Action, WindowID: cmd.WindowID, At: time.Now().UnixMilli()},
	})
	// Brief sampling operations do not need two UI refreshes each.
	if s.changed != nil {
		notify := s.changed
		timer := time.AfterFunc(150*time.Millisecond, func() { notify(room) })
		defer func() {
			s.running.Store(nil)
			if !timer.Stop() || agentChanged {
				s.notify()
			}
		}()
	} else {
		defer s.running.Store(nil)
	}
	var app string
	if cmd.WindowID != 0 {
		cmd.appName = &app
	}
	var identity string
	var controls []Element
	if cmd.Action == "screenshot" {
		if cmd.Observe && cmd.WindowID != 0 {
			cmd.elements = &controls
		}
		cmd.frameIdentity = &identity
	}
	var effect string
	cmd.effect = &effect
	data, err := s.driver.Execute(ctx, cmd)
	if err != nil {
		if ctx.Err() == nil {
			s.progress = observationProgress{}
			s.preview.Marker = nil
			s.preview.Warning = ""
			s.recordPreview(cmd, Result{}, previewFailure(err))
			s.failures.record(agentID, cmd)
		}
		if errors.Is(err, ErrWindowGone) && s.sharedWindow != 0 {
			s.revoke()
		}
		return Result{}, err
	}
	if s.notifiedIdle {
		s.notifiedIdle = false
		agentChanged = true
	}
	s.sharedUntil = time.Now().Add(shareIdle)
	if s.turnActive == nil {
		s.cleanupAfter(shareIdle - time.Minute)
	}
	if s.failures.matches(agentID, cmd) {
		s.failures = driverFailures{}
	}
	result := Result{Data: data, Effect: effect, before: before, Elements: controls}
	if cmd.Action == "screenshot" {
		s.preview.App = app
		var bounds [4]int
		if cmd.WindowID != 0 {
			header, imageData, ok := bytes.Cut(data, []byte{'\n'})
			if !ok || json.Unmarshal(header, &bounds) != nil || bounds[2] <= 0 || bounds[3] <= 0 || len(imageData) == 0 {
				return Result{}, errors.New("desktop driver returned an invalid window screenshot")
			}
			result.Data = imageData
		}
		if cfg, err := png.DecodeConfig(bytes.NewReader(result.Data)); err == nil {
			result.Width, result.Height = cfg.Width, cfg.Height
		}
		s.frameWidth, s.frameHeight = result.Width, result.Height
		// AX snapshots expire handles even when the visible pixels did not
		// change. Rotate input revisions independently of visual comparisons.
		refreshRefs := s.frameControls != 0 || len(controls) != 0
		s.frameControls = len(controls)
		s.frameNative = cmd.NativeResolution
		digest := sha256.Sum256(data)
		if refreshRefs || s.frameRevision == 0 || s.frameWindow != cmd.WindowID || s.frameDigest != digest || s.frameIdentity != identity {
			s.frameIdentity = identity
			s.nextRevision++
			s.frameRevision = s.nextRevision
			clear(s.frameObservers)
			s.frameWindow = cmd.WindowID
			s.frameBounds = bounds
			s.frameDigest = digest
		}
		if s.frameObservers == nil {
			s.frameObservers = make(map[string]struct{})
		}
		s.frameObservers[agentID] = struct{}{}
		result.FrameRevision = s.frameRevision
		// Only omit an image when this caller explicitly references its own prior observation.
		result.Unchanged = observed && cmd.FrameRevision != 0 && cmd.FrameRevision == s.frameRevision
		if prev := cmd.previous; prev != nil {
			changed := prev.digest != digest || prev.identity != identity
			result.ScreenChanged = &changed
			result.Unchanged = prev.reusable && !changed
		}
	}

	s.observeProgress(agentID, cmd, &result)
	s.recordPreview(cmd, result, "")
	return result, nil
}

// Recheck the same responsible process without capturing or sending input.
func (s *Session) RecheckInput(ctx context.Context, room, share string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.room != room || share == "" || share != s.shareID {
		return ErrShareChanged
	}
	d, ok := s.driver.(*CuaDriver)
	if !ok || d.input == nil || d.session == nil {
		return ErrDesktopDependency
	}
	if err := d.checkPermissions(ctx); err != nil {
		return err
	}
	if !*d.input {
		return ErrInputPermission
	}
	return nil
}
