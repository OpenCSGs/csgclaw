package computeruse

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
)

// Executor binds every step and every polling sample to the original grant.
// No lock is held while waiting or planning the next action.
type Executor struct {
	guard              *planGuard
	Session            *Session
	Room, Agent, Share string
	Authorize          func() error
}

// The session lock protects both epochs. Other callers remain free to
// interrupt a plan, but a plan must not continue through intervening input.
type planGuard struct{ epoch uint64 }

func (e Executor) Guarded() Executor {
	e.Session.mu.Lock()
	defer e.Session.mu.Unlock()
	e.guard = &planGuard{e.Session.inputEpoch}
	return e
}

func (e Executor) Do(ctx context.Context, cmd Command) (Result, error) {
	if e.Share == "" {
		return Result{}, ErrInactive
	}
	cmd.ExpectedShare = e.Share
	cmd.plan = e.guard
	cmd.deferredImage = true
	start := time.Now()
	result, err := e.Session.ExecuteAuthorized(ctx, e.Room, e.Agent, cmd, e.Authorize)
	slog.DebugContext(ctx, "desktop operation", "action", cmd.Action, "duration_ms", time.Since(start).Milliseconds(), "failed", err != nil)
	return result, err
}

// WindowInfo excludes the operator's private selection credential.
type WindowInfo struct {
	ID        uint32  `json:"id"`
	App       string  `json:"app,omitempty"`
	Bounds    *[4]int `json:"bounds,omitempty"`
	Frontmost *bool   `json:"frontmost,omitempty"`
	AppActive *bool   `json:"app_active,omitempty"`
	Title     string  `json:"title"`
}

type Wait struct {
	Region    []int  `json:"region"`
	Condition string `json:"condition"`
	TimeoutMS int    `json:"timeout_ms"`
	StableMS  int    `json:"stable_ms"`
	Label     string `json:"label"`
}

func (w Wait) Validate(cmd Command) error {
	if w.Region != nil && (len(w.Region) != 4 || w.Condition != "screen_stable" || w.Region[2] <= 0 || w.Region[3] <= 0) {
		return errors.New("region requires screen_stable and [x,y,width,height]")
	}
	if w.TimeoutMS < 0 || w.TimeoutMS > 10000 || w.StableMS < 0 || w.StableMS > 3000 || len(w.Label) > 256 {
		return errors.New("invalid desktop wait limits")
	}
	switch w.Condition {
	case "screen_stable":
		return nil
	case "screen_changed":
		if cmd.FrameRevision != 0 {
			return nil
		}
	case "focused", "window_closed":
		if cmd.WindowID != 0 {
			return nil
		}
	case "window_opened", "element_visible", "element_enabled":
		if strings.TrimSpace(w.Label) != "" && (w.Condition == "window_opened" || cmd.WindowID != 0) {
			return nil
		}
	}
	return errors.New("invalid wait condition or missing window_id, label or frame_revision")
}

// WaitFor returns only the last observation. A timeout never retries an input.
func (e Executor) WaitFor(ctx context.Context, cmd Command, w Wait) (Result, bool, error) {
	if err := w.Validate(cmd); err != nil {
		return Result{}, false, err
	}
	timeout := time.Duration(w.TimeoutMS) * time.Millisecond
	if timeout == 0 {
		timeout = 3 * time.Second
	}
	stable := time.Duration(w.StableMS) * time.Millisecond
	if stable == 0 {
		stable = 250 * time.Millisecond
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// Compare the original visible state across every sample, even when
	// an AX refresh rotated the element handles without changing the image.
	if w.Condition == "screen_changed" && cmd.previous == nil {
		s := e.Session
		s.mu.Lock()
		_, observed := s.frameObservers[e.Agent]
		if observed && s.shareID == e.Share && s.room == e.Room && cmd.WindowID == s.frameWindow && s.frameRevision == cmd.FrameRevision {
			cmd.previous = &frameReference{s.frameDigest, s.frameIdentity, s.frameNative, s.frameControls == 0}
		}
		s.mu.Unlock()
		if cmd.previous == nil {
			return Result{}, false, ErrFrame
		}
	}
	var last Result
	var stability stabilityObserver
	timedOut := func() (Result, bool, error) {
		if err := parent.Err(); err != nil {
			return Result{}, false, err
		}
		if err := e.Check(); err != nil {
			return Result{}, false, err
		}
		return last, false, nil
	}
	start := time.Now()

	for {
		sample := Command{Action: "screenshot", WindowID: cmd.WindowID, FrameRevision: cmd.FrameRevision, NativeResolution: cmd.NativeResolution}
		if w.Condition == "screen_changed" {
			sample.previous = cmd.previous
		}
		var focused bool
		switch w.Condition {
		case "focused":
			sample.focus = &focused
		case "window_opened", "window_closed":
			sample = Command{Action: "list_windows"}
		case "element_visible", "element_enabled":
			sample.Observe = true
		}
		if w.Condition == "window_closed" && e.Session.State(e.Room).WindowID == cmd.WindowID {
			sample = Command{Action: "screenshot", WindowID: cmd.WindowID}
		}
		frame, err := e.Do(ctx, sample)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
			return timedOut()
		}
		if w.Condition == "window_closed" && errors.Is(err, errWindowClosed) {
			return Result{}, true, nil
		}
		if err != nil {
			return Result{}, false, err
		}
		now := time.Now()

		last = frame
		match := false
		switch w.Condition {
		case "focused":
			match = focused
		case "screen_changed":
			match = !frame.Unchanged
			if frame.ScreenChanged != nil {
				match = *frame.ScreenChanged
			}
		case "screen_stable":
			duration, err := stability.sample(now, frame, w.Region)
			if err != nil {
				return Result{}, false, err
			}
			match = duration >= stable
		case "element_visible", "element_enabled":
			for _, el := range frame.Elements {
				if el.Label == w.Label && (w.Condition == "element_visible" || el.Enabled != nil && *el.Enabled) {
					match = true
					break
				}
			}
		default:
			if sample.Action == "screenshot" {
				break
			}
			var windows []WindowInfo
			if err := json.Unmarshal(frame.Data, &windows); err != nil {
				return Result{}, false, err
			}
			match = w.Condition == "window_closed"
			for _, win := range windows {
				if w.Condition == "window_opened" && (win.App == w.Label || win.Title == w.Label) {
					last.MatchedWindow = win.ID
					match = true
					break
				}
				if win.ID == cmd.WindowID && w.Condition != "window_opened" {
					match = false
					break
				}
			}
			last.Data = nil
		}
		if match {
			return last, true, nil
		}
		delay := 125 * time.Millisecond
		if time.Since(start) > time.Second {
			delay = 300 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return timedOut()
		case <-time.After(delay):
		}
	}
}

// CaptureAfter returns early on a visible change. If the first sample still
// matches the input, allow one more paint without replaying the action.
func (e Executor) CaptureAfter(ctx context.Context, next Command) (Result, error) {
	for i := 0; ; i++ {
		delay := 80 * time.Millisecond
		if i > 0 {
			delay = 140 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(delay):
		}
		frame, err := e.Do(ctx, next)
		if err != nil || i == 1 || frame.ScreenChanged == nil || *frame.ScreenChanged {
			return frame, err
		}
	}
}

func (e Executor) ShareDone() (<-chan struct{}, error) {
	s := e.Session
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if e.Share == "" || s.room != e.Room || s.shareID != e.Share {
		return nil, ErrShareChanged
	}
	if e.guard != nil && e.guard.epoch != s.inputEpoch {
		return nil, ErrFrame
	}
	if e.Authorize != nil {
		if err := e.Authorize(); err != nil {
			return nil, err
		}
	}
	return s.shareDone, nil
}

func (e Executor) Check() error {
	_, err := e.ShareDone()
	return err
}

// ScrollUntil checks the AX label before moving and after each paint. An
// unavailable tree or a stationary view ends the search without guessing.
func (e Executor) ScrollUntil(ctx context.Context, cmd Command, label string, frame Result, limit int) (Result, []string, string, error) {
	var effects []string
	var err error
	if len(frame.Elements) == 0 {
		frame, err = e.Do(ctx, Command{Action: "screenshot", Observe: true, WindowID: cmd.WindowID})
	}
	for err == nil {
		if len(frame.Elements) == 0 {
			return frame, effects, "controls_unavailable", nil
		}
		for _, el := range frame.Elements {
			if el.Label == label {
				return frame, effects, "", nil
			}
		}
		if frame.ScreenChanged != nil && !*frame.ScreenChanged && len(effects) > 0 {
			return frame, effects, "no_progress", nil
		}
		if len(effects) >= min(limit, 5) {
			return frame, effects, "scroll_limit", nil
		}
		cmd.FrameRevision = frame.FrameRevision
		action, actionErr := e.Do(ctx, cmd)
		if actionErr != nil {
			return Result{}, effects, "", actionErr
		}
		effect := action.Effect
		if effect == "" {
			effect = "dispatched"
		}
		effects = append(effects, effect)
		if effect == "partial" {
			return Result{}, effects, "partial", nil
		}
		next := action.FollowUpCapture(cmd)
		next.Observe = true
		frame, err = e.CaptureAfter(ctx, next)
	}
	return Result{}, effects, "", err
}
