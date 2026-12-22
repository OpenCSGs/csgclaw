package computeruse

import (
	"crypto/sha256"
	"time"
)

// Compare successive observations, including those taken after a click, since
// a click invalidates the input revision even when it changes no pixels.
type observationProgress struct {
	agent          string
	window         uint32
	digest         [sha256.Size]byte
	frames, clicks int
	click          *PreviewAction
	button         string
	last           time.Time
}

func (s *Session) observeProgress(agent string, cmd Command, result *Result) {
	p := &s.progress
	now := time.Now()
	s.preview.Warning = ""
	s.preview.Marker = nil
	if p.agent != agent || p.window != cmd.WindowID || now.Sub(p.last) > 30*time.Second {
		*p = observationProgress{}
	}
	switch cmd.Action {
	case "click", "double_click":
		if cmd.Ref != 0 {
			*p = observationProgress{}
			break
		}
		point := [2]int{cmd.X, cmd.Y}
		if p.click == nil || *p.click.Point != point || p.click.Action != cmd.Action || p.button != cmd.Button {
			p.clicks = 0
		}
		p.clicks++
		p.frames = 0
		p.button = cmd.Button
		p.click = &PreviewAction{Action: cmd.Action, At: now.UnixMilli(), WindowID: cmd.WindowID, Point: &point}
	case "screenshot":
		if p.digest != s.frameDigest {
			*p = observationProgress{agent: agent, window: cmd.WindowID, digest: s.frameDigest}
		}
		p.frames++
		if p.clicks >= 3 {
			s.preview.Warning = "click"
			result.Hint = "Repeated clicks at this position did not change the screenshot. Check the target and focus before trying another approach."
		} else if p.frames >= 3 {
			s.preview.Warning = "screen"
			result.Hint = "The last screenshots are identical. If waiting for a load, wait before checking again. Otherwise change approach or report the blocker."
		}
	default:
		*p = observationProgress{}
	}
	p.last = now
	s.preview.Marker = p.click
}
