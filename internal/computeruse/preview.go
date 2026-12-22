package computeruse

import (
	"errors"
	"time"
)

// AgentPreview keeps one observation and a short, room-scoped activity trail.
// Never retain command arguments, key names, clipboard data or typed text.
type AgentPreview struct {
	Stats      PreviewStats    `json:"stats"`
	App        string          `json:"app,omitempty"`
	Warning    string          `json:"warning,omitempty"`
	Marker     *PreviewAction  `json:"marker,omitempty"`
	Image      []byte          `json:"-"`
	Revision   uint64          `json:"revision"`
	CapturedAt int64           `json:"capturedAt"`
	WindowID   uint32          `json:"windowID"`
	Actions    []PreviewAction `json:"actions"`
	Running    *PreviewAction  `json:"running,omitempty"`
}

// Per-share counts reflect the MCP image payload, not estimated model tokens.
type PreviewStats struct {
	Actions     uint64 `json:"actions"`
	Screenshots uint64 `json:"screenshots"`
	Repeated    uint64 `json:"repeated"`
	ImageBytes  uint64 `json:"imageBytes"`
	Omitted     uint64 `json:"omitted"`
}

type PreviewAction struct {
	Action   string  `json:"action"`
	At       int64   `json:"at"`
	WindowID uint32  `json:"windowID,omitempty"`
	Failure  string  `json:"failure,omitempty"`
	Point    *[2]int `json:"point,omitempty"`
}

func (s *Session) recordPreview(cmd Command, result Result, failure string) {
	now := time.Now().UnixMilli()
	p := &s.preview
	p.Stats.Actions++
	action := PreviewAction{Failure: failure, Action: cmd.Action, At: now, WindowID: cmd.WindowID}
	if failure == "" {
		switch cmd.Action {
		case "screenshot":
			p.Stats.Screenshots++
			if p.Revision == result.FrameRevision {
				p.Stats.Repeated++
			}
			if cmd.deferredImage || result.Unchanged {
				p.Stats.Omitted++
			} else {
				p.Stats.ImageBytes += uint64(len(result.Data))
			}
			p.Image = result.Data
			p.CapturedAt = now
			p.WindowID = cmd.WindowID
			p.Revision = result.FrameRevision
		case "click", "move", "double_click":
			if cmd.Ref == 0 {
				action.Point = &[2]int{cmd.X, cmd.Y}
			}
		case "drag":
			action.Point = &[2]int{cmd.ToX, cmd.ToY}
		}
	}
	const limit = 5
	if len(p.Actions) == limit {
		p.Actions = p.Actions[1:]
	}
	p.Actions = append(p.Actions, action)
}

// AgentView never calls the driver or grants input rights to the observer.
func (s *Session) AgentView(room, share string, since uint64) (AgentPreview, error) {
	if a := s.running.Load(); a != nil && a.room == room && a.share == share {
		if !time.Now().Before(a.until) || (a.turnActive != nil && !a.turnActive()) {
			return AgentPreview{}, ErrInactive
		}
		p := a.preview
		p.Running = &a.action
		if p.Revision == since {
			p.Image = nil
		}
		return p, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.room == "" || s.room != room {
		return AgentPreview{}, ErrInactive
	}
	if share != s.shareID {
		return AgentPreview{}, ErrShareChanged
	}
	p := s.preview

	if p.Revision == since {
		p.Image = nil
	}
	return p, nil
}

type runningAction struct {
	state       State
	room, share string
	until       time.Time
	turnActive  func() bool
	preview     AgentPreview
	action      PreviewAction
}

// Limit repeated failures of the same driver operation without storing its input.
type driverFailures struct {
	agent, action string
	window        uint32
	count         int
	until         time.Time
}

func (f driverFailures) matches(agent string, c Command) bool {
	return f.agent == agent && f.action == c.Action && f.window == c.WindowID
}

func (f *driverFailures) record(agent string, c Command) {
	if !f.matches(agent, c) || time.Now().After(f.until) {
		*f = driverFailures{agent: agent, action: c.Action, window: c.WindowID}
	}
	f.count++
	f.until = time.Now().Add(time.Minute)
	if f.count >= 3 {
		f.until = time.Now().Add(15 * time.Second)
	}
}

func previewFailure(err error) string {
	switch {
	case errors.Is(err, ErrProtectedPrompt):
		return "protected"
	case errors.Is(err, ErrUnconfirmed):
		return "unconfirmed"
	case errors.Is(err, ErrScreenPermission):
		return "screen"
	case errors.Is(err, ErrInputPermission):
		return "input"
	case errors.Is(err, ErrWindowGone):
		return "gone"
	case errors.Is(err, ErrWindowFocus):
		return "focus"
	case errors.Is(err, ErrWindowChanged):
		return "window"
	default:
		return "failed"
	}
}

// RecordImage counts bytes delivered to MCP after encoding. Polling samples
// and observations returned as elements alone stay counted as omitted.
func (e Executor) RecordImage(size int) {
	if size <= 0 {
		return
	}
	s := e.Session
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Share != "" && e.Share == s.shareID && s.preview.Stats.Omitted > 0 {
		s.preview.Stats.Omitted--
		s.preview.Stats.ImageBytes += uint64(size)
	}
}
