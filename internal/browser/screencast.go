package browser

import (
	"context"
	"errors"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

// Screencast is read-only. Only a token-authenticated screenshot can arm
// input for a new viewport revision. Empty frames are revision heartbeats.
func (s *Service) Screencast(ctx context.Context, room, id string, send func(Frame) error) error {
	e, release, err := s.acquire(ctx, room, id)
	if err != nil {
		return err
	}
	host, ok := e.host.(*rodHost)
	s.mu.Lock()
	available := ok && !e.casting
	if available {
		e.casting = true
	}
	s.mu.Unlock()
	release()
	// CDP has one start/stop switch per target. Additional viewers use HTTP.
	if !available {
		return errors.New("screencast unavailable")
	}
	defer func() { s.mu.Lock(); e.casting = false; s.mu.Unlock() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	page := host.page.Context(ctx)
	events := page.Event()
	quality := 82
	if err = (proto.PageStartScreencast{Format: proto.PageStartScreencastFormatJpeg, Quality: &quality}).Call(page); err != nil {
		return err
	}
	defer func() {
		cleanup, done := context.WithTimeout(s.ctx, 2*time.Second)
		defer done()
		_ = (proto.PageStopScreencast{}).Call(host.page.Context(cleanup))
	}()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		var event proto.PageScreencastFrame
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, open := <-events:
			if !open {
				return ErrNotFound
			}
			if !msg.Load(&event) {
				continue
			}
		case <-tick.C:
			// Static pages have no frame events. Refresh navigation state and
			// keep a visible session alive without renewing a user's control.
			_, unlock, err := s.acquire(ctx, room, id)
			if err != nil {
				return err
			}
			err = s.update(ctx, e)
			unlock()
			if err != nil {
				return err
			}
		}
		s.mu.Lock()
		revision := e.controlRevision
		changed := e.controlChanged
		live := s.sessions[id] == e
		s.mu.Unlock()
		if !live {
			return ErrNotFound
		}
		if event.Metadata == nil || event.Metadata.Timestamp == 0 || !event.Metadata.Timestamp.Time().Before(changed) {
			if err = send(Frame{Data: event.Data, Revision: revision}); err != nil {
				return err
			}
		}
		// Acknowledge only after delivery so Chromium bounds in-flight frames.
		if event.Data != nil {
			if err = (proto.PageScreencastFrameAck{SessionID: event.SessionID}).Call(page); err != nil {
				return err
			}
		}
	}
}
