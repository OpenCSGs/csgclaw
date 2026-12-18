package computeruse

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrBusy         = errors.New("desktop is already shared; stop the active share first")
	ErrInactive     = errors.New("share the desktop from the Web UI first")
	ErrHandoff      = errors.New("desktop control is changing; try again after the handoff")
	ErrShareChanged = errors.New("desktop sharing changed; reopen the current share explicitly")
	ErrScope        = errors.New("this action is outside the shared window")
	ErrFrame        = errors.New("desktop frame is stale; capture a fresh screenshot")
	ErrControl      = errors.New("desktop input is currently reserved for its controller")
)

const (
	controlTTL = 30 * time.Second
	shareTTL   = 30 * time.Minute
)

type State struct {
	ShareID    string `json:"share_id,omitempty"`
	Shared     bool   `json:"shared"`
	Controlled bool   `json:"controlled"`
	WindowID   uint32 `json:"window_id,omitempty"`
}

type Session struct {
	driver         Driver
	sharedWindow   uint32
	windowBinding  string
	windowIdentity string
	mu             sync.Mutex
	room           string
	shareID        string
	cleanupTimer   *time.Timer
	closed         bool
	sharedUntil    time.Time
	token          string
	controlUntil   time.Time
	transition     atomic.Int32
	epoch          atomic.Uint64
	frameObservers map[string]struct{}
	frameDigest    [sha256.Size]byte
	frameRevision  uint64
	frameWindow    uint32
	frameBounds    [4]int
	nextRevision   uint64
}

func New(driver Driver) *Session { return &Session{driver: driver} }

func (s *Session) expire() {
	now := time.Now()
	if s.room != "" && !now.Before(s.sharedUntil) {
		s.revoke()
	}
	if s.token != "" && !now.Before(s.controlUntil) {
		s.invalidateObservation()
		s.token = ""
	}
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
	if s.cleanupTimer != nil {
		s.cleanupTimer.Stop()
		s.cleanupTimer = nil
	}
	if driver, ok := s.driver.(interface{ Close() error }); ok {
		_ = driver.Close()
	}
	s.invalidateObservation()
	s.room, s.token, s.windowBinding, s.windowIdentity, s.shareID, s.sharedWindow = "", "", "", "", "", 0
}

func (s *Session) invalidateObservation() {
	s.epoch.Add(1)
	clear(s.frameObservers)
	s.frameRevision = 0
}

func (s *Session) State(room string) State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.room != room {
		return State{}
	}
	return State{Shared: true, Controlled: s.token != "", WindowID: s.sharedWindow, ShareID: s.shareID}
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrInactive
	}
	s.expire()
	if s.room != "" {
		if s.room == room && s.sharedWindow == windowID {
			return s.shareID, nil
		}
		return "", ErrBusy
	}
	var generation [16]byte
	if _, err := rand.Read(generation[:]); err != nil {
		return "", err
	}
	cmd := Command{Action: "screenshot"}
	if windowID != 0 {
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", err
		}
		cmd = Command{Action: "bind_window", WindowID: windowID, windowBinding: hex.EncodeToString(nonce[:]), windowSelection: selection}
	}
	data, err := s.driver.Execute(ctx, cmd)
	if err != nil {
		if s.room == "" && s.cleanupTimer == nil {
			s.revoke()
		}
		return "", err
	}
	s.invalidateObservation()
	s.room, s.token, s.shareID = room, "", hex.EncodeToString(generation[:])
	s.sharedWindow, s.windowBinding, s.windowIdentity = windowID, cmd.windowBinding, ""
	if windowID != 0 {
		s.windowIdentity = strings.TrimSpace(string(data))
	}
	s.sharedUntil = time.Now().Add(shareTTL)
	s.cleanupAfter(shareTTL)
	return s.shareID, nil
}

func (s *Session) Stop(room, expectedShare string) error {
	s.transition.Add(1)
	defer s.transition.Add(-1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.room == room {
		if expectedShare != "" && s.shareID != expectedShare {
			return ErrShareChanged
		}
		s.revoke()
	}
	return nil
}

func (s *Session) Take(room, expectedShare string) (string, error) {
	s.transition.Add(1)
	defer s.transition.Add(-1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.room != room {
		return "", ErrInactive
	}
	if expectedShare != "" && s.shareID != expectedShare {
		return "", ErrShareChanged
	}
	if s.token != "" {
		return "", ErrControl
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	s.invalidateObservation()
	s.token = hex.EncodeToString(secret[:])
	s.controlUntil = time.Now().Add(controlTTL)
	return s.token, nil
}

// RenewControl keeps an existing takeover alive without capturing a new frame.
func (s *Session) RenewControl(room, token, expectedShare string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transition.Load() != 0 {
		return ErrHandoff
	}
	s.expire()
	if s.room != room {
		return ErrInactive
	}
	if expectedShare != s.shareID {
		return ErrShareChanged
	}
	if !s.ownsControl(token) {
		return ErrControl
	}
	s.controlUntil = time.Now().Add(controlTTL)
	return nil
}

func (s *Session) Release(room, token, expectedShare string) error {
	s.transition.Add(1)
	defer s.transition.Add(-1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.room == room && expectedShare != "" && s.shareID != expectedShare {
		return ErrShareChanged
	}
	if s.room != room || !s.ownsControl(token) {
		return ErrControl
	}
	s.invalidateObservation()
	s.token = ""
	return nil
}

func (s *Session) ownsControl(token string) bool {
	return s.token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) == 1
}

type Result struct {
	Data           []byte
	FrameRevision  uint64
	UserControlled bool
}

// Execute serializes desktop work. A handoff drains the active operation and
// rejects requests still waiting for the previous ownership epoch.
func (s *Session) Execute(ctx context.Context, room, token, agentID string, cmd Command) (Result, error) {
	return s.ExecuteAuthorized(ctx, room, token, agentID, cmd, nil)
}

// ExecuteAuthorized rechecks caller permissions after reaching the front of the
// desktop queue. authorize must not call back into the session.
func (s *Session) ExecuteAuthorized(ctx context.Context, room, token, agentID string, cmd Command, authorize func() error) (Result, error) {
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
	if cmd.ExpectedShare != "" && s.shareID != cmd.ExpectedShare {
		return Result{}, ErrShareChanged
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if cmd.Action == "bind_window" {
		return Result{}, ErrScope
	}
	if s.sharedWindow != 0 {
		switch cmd.Action {
		case "screenshot", "click", "move", "drag", "key", "activate_window":
			if agentID == "" {
				cmd.WindowID = s.sharedWindow
			} else if cmd.WindowID != s.sharedWindow {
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

	owner := ""
	if agentID != "" {
		owner = "agent:" + agentID
		if s.token != "" {
			return Result{}, ErrControl
		}
	} else if cmd.Action != "screenshot" || token != "" {
		if !s.ownsControl(token) {
			return Result{}, ErrControl
		}
		owner = token
		s.controlUntil = time.Now().Add(controlTTL)
	}
	operatorActivation := agentID == "" && s.sharedWindow != 0 && cmd.Action == "activate_window"
	_, observed := s.frameObservers[owner]
	if cmd.Action != "screenshot" && cmd.Action != "list_windows" && !observed && !operatorActivation {
		return Result{}, ErrFrame
	}
	switch {
	case cmd.RequiresFrameRevision():
		if s.frameRevision == 0 || cmd.FrameRevision != s.frameRevision || cmd.WindowID != s.frameWindow {
			return Result{}, ErrFrame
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
	if cmd.Action != "screenshot" && cmd.Action != "clipboard_read" && cmd.Action != "list_windows" {
		s.frameRevision = 0
		clear(s.frameObservers)
		if observed {
			// The caller can continue global keyboard input, but other Agents
			// must observe the desktop again after a mutation.
			s.frameObservers[owner] = struct{}{}
		}
	}
	data, err := s.driver.Execute(ctx, cmd)
	if err != nil {
		if errors.Is(err, ErrWindowGone) && s.sharedWindow != 0 {
			s.revoke()
		}
		return Result{}, err
	}
	result := Result{Data: data, UserControlled: s.token != ""}
	if cmd.Action == "screenshot" {
		var bounds [4]int
		if cmd.WindowID != 0 {
			header, png, ok := bytes.Cut(data, []byte{'\n'})
			if !ok || json.Unmarshal(header, &bounds) != nil || bounds[2] <= 0 || bounds[3] <= 0 || len(png) == 0 {
				return Result{}, errors.New("desktop driver returned an invalid window screenshot")
			}
			result.Data = png
		}
		if owner == "" {
			return result, nil
		}
		digest := sha256.Sum256(data)
		if s.frameRevision == 0 || s.frameWindow != cmd.WindowID || s.frameDigest != digest {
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
		s.frameObservers[owner] = struct{}{}
		result.FrameRevision = s.frameRevision
	}
	return result, nil
}
