package browser

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"time"
)

const ControlHeader = "X-CSGClaw-Browser-Control"
const FrameHeader = "X-CSGClaw-Browser-Frame"
const controlLifetime = 30 * time.Second

var ErrUserControl = errors.New("browser is controlled by a user; wait until control is released")
var ErrControlRequired = errors.New("take over the browser and load its current frame before sending input")

type UserControl struct {
	Session State  `json:"session"`
	Token   string `json:"token"`
}

// Caller holds Service.mu. A queued screencast frame from before this
// transition must not be labelled with the new input revision.
func (e *session) invalidateFrame() {
	e.controlFrameReady = false
	e.controlRevision++
	e.controlChanged = time.Now()
}

func (s *Service) userControlledLocked(e *session) bool {
	return e.controlToken != "" && time.Now().Before(e.controlUntil)
}
func (s *Service) stateLocked(e *session) State {
	state := e.state
	state.UserControlled = s.userControlledLocked(e)
	return state
}
func (s *Service) checkControl(e *session, token string, required bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := s.userControlledLocked(e)
	if token != "" {
		if !active || subtle.ConstantTimeCompare([]byte(token), []byte(e.controlToken)) != 1 {
			return ErrControlRequired
		}
		e.controlUntil = time.Now().Add(controlLifetime)
		return nil
	}
	if required {
		return ErrControlRequired
	}
	if active {
		return ErrUserControl
	}
	return nil
}

// requiresControlFrame guards coordinate-based streaming inputs against stale
// screenshots. Native desktop viewers display the live WebContentsView and do
// not poll frames, so their lease-authenticated toolbar navigation commands do
// not require a screenshot frame unless the caller explicitly sent one.
func (s *Service) requiresControlFrame(e *session, c Command) bool {
	s.mu.Lock()
	host := e.state.Host
	s.mu.Unlock()
	if host != "desktop" {
		return true
	}
	switch c.Action {
	case "navigate", "back", "forward", "reload":
		return c.FrameRevision != 0
	default:
		return true
	}
}

// syncHostLock mirrors the control gate into the page itself. The desktop view
// accepts input from the person at the keyboard, so it must ignore that input
// unless they hold control; otherwise a stray click would race the Agent's
// document. A server-side page has no local input and ignores this.
func (s *Service) syncHostLock(ctx context.Context, e *session) {
	if e.host == nil {
		return
	}
	s.mu.Lock()
	locked := !s.userControlledLocked(e)
	changed := locked != e.hostLocked
	e.hostLocked = locked
	s.mu.Unlock()
	if !changed {
		return
	}
	if err := e.host.SetInputLock(ctx, locked); err != nil {
		// The token gate still holds without the page-level lock, so report the
		// failure instead of tearing down a page the Agent can keep using.
		s.mu.Lock()
		e.hostLocked = !locked
		s.mu.Unlock()
	}
}

func (s *Service) TakeControl(ctx context.Context, room, id string) (UserControl, error) {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return UserControl{}, err
	}
	defer release()
	s.mu.Lock()
	if s.userControlledLocked(e) {
		s.mu.Unlock()
		return UserControl{}, ErrUserControl
	}
	token, err := e.grantControlLocked()
	if err != nil {
		s.mu.Unlock()
		return UserControl{}, err
	}
	state := s.stateLocked(e)
	s.mu.Unlock()
	_ = e.endDrag(ctx)
	s.syncHostLock(ctx, e)
	return UserControl{Session: state, Token: token}, nil
}

func (s *Service) ReleaseControl(ctx context.Context, room, id, token string) (State, error) {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return State{}, err
	}
	defer release()
	s.mu.Lock()
	if s.userControlledLocked(e) && (token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(e.controlToken)) != 1) {
		s.mu.Unlock()
		return State{}, ErrControlRequired
	}
	e.controlToken = ""
	e.controlUntil = time.Time{}
	state := s.stateLocked(e)
	s.mu.Unlock()
	s.syncHostLock(ctx, e)
	return state, e.endDrag(ctx)
}

func (s *Service) RunUser(ctx context.Context, room, id string, command Command, token string) (State, error) {
	return s.run(ctx, room, id, command, token, true)
}

// RenewControl extends a control lease without touching the page. The desktop
// view is driven straight from the person at the keyboard, so unlike the
// server-side stream no frame request arrives to keep the lease alive.
func (s *Service) RenewControl(ctx context.Context, room, id, token string) (State, error) {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return State{}, err
	}
	defer release()
	if err := s.checkControl(e, token, true); err != nil {
		// The lease ran out: hand the page back to the Agent's input lock.
		s.syncHostLock(ctx, e)
		return State{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked(e), nil
}
func (s *Service) CloseAgentSession(ctx context.Context, room, id string) error {
	return s.closeSessionWithControl(ctx, room, id, time.Time{}, true)
}
func (s *Service) UserScreenshot(ctx context.Context, room, id string, full bool, token string) (Frame, error) {
	return s.capture(ctx, room, id, full, token)
}

func (e *session) grantControlLocked() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	e.controlToken = hex.EncodeToString(raw)
	e.controlUntil = time.Now().Add(controlLifetime)
	e.invalidateFrame()
	return e.controlToken, nil
}
