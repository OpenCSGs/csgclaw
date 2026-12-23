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
		if err := e.endDrag(ctx); err != nil {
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
			_ = e.endDrag(ctx)
			return err
		}
		if c.Action == "pointer_up" {
			return e.endDrag(ctx)
		}
		e.dragTimer.Stop()
	}
	room, id := e.state.RoomID, e.state.ID
	var timer *time.Timer
	timer = time.AfterFunc(15*time.Second, func() {
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
		defer cancel()
		current, unlock, err := s.lockSession(ctx, room, id, false)
		if err != nil {
			return
		}
		defer unlock()
		if current == e && current.dragTimer == timer {
			_ = current.endDrag(ctx)
		}
	})
	e.dragTimer = timer
	return nil
}

func (e *session) endDrag(ctx context.Context) error {
	if e.dragTimer == nil {
		return nil
	}
	e.dragTimer.Stop()
	e.dragTimer = nil
	h, ok := e.host.(*rodHost)
	if !ok {
		return errors.New("drag requires a server browser")
	}
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return h.page.Context(bounded).Mouse.Up(proto.InputMouseButtonLeft, 1)
}
