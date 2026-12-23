package browser

import (
	"context"
	"errors"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

// All pointer transitions run under the session gate, including cleanup.
// Bound a lost mouse-up even if frame requests continue renewing control.
func (s *Service) drag(ctx context.Context, e *session, c Command) error {
	h, ok := e.host.(*rodHost)
	if !ok {
		return errors.New("drag requires a server browser")
	}
	mouse := h.page.Context(ctx).Mouse
	if c.Action == "pointer_down" {
		if err := e.endDrag(); err != nil {
			return err
		}
		if err := mouse.MoveTo(proto.Point{X: c.X, Y: c.Y}); err != nil {
			return err
		}
		if err := mouse.Down(proto.InputMouseButtonLeft, 1); err != nil {
			return err
		}
	} else {
		if e.dragTimer == nil {
			return errors.New("pointer is not pressed")
		}
		if err := mouse.MoveTo(proto.Point{X: c.X, Y: c.Y}); err != nil {
			_ = e.endDrag()
			return err
		}
		if c.Action == "pointer_up" {
			return e.endDrag()
		}
		e.dragTimer.Stop()
	}
	room, id := e.state.RoomID, e.state.ID
	var timer *time.Timer
	timer = time.AfterFunc(15*time.Second, func() {
		current, unlock, err := s.lockSession(s.ctx, room, id, false)
		if err != nil {
			return
		}
		defer unlock()
		if current == e && current.dragTimer == timer {
			_ = current.endDrag()
		}
	})
	e.dragTimer = timer
	return nil
}

func (e *session) endDrag() error {
	if e.dragTimer == nil {
		return nil
	}
	e.dragTimer.Stop()
	if err := e.host.(*rodHost).page.Mouse.Up(proto.InputMouseButtonLeft, 1); err != nil {
		return err
	}
	e.dragTimer = nil
	return nil
}
