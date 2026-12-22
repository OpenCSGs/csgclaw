package computeruse

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

type pagingDriver struct {
	page       int
	stationary bool
}

func (d *pagingDriver) Execute(_ context.Context, c Command) ([]byte, error) {
	switch c.Action {
	case "scroll":
		d.page++
	case "screenshot":
		if c.elements != nil {
			*c.elements = []Element{{Role: "AXTab", Label: fmt.Sprintf("Page %d", d.page), Ref: 1}}
		}
		page := d.page
		if d.stationary {
			page = 0
		}
		return []byte(fmt.Sprintf("[0,0,100,100]\nimage-%d", page)), nil
	}
	return nil, nil
}
func TestDesktopLocalScroll(t *testing.T) {
	for _, tc := range []struct {
		label string
		stop  string
		count int
		fixed bool
	}{
		{"Page 0", "", 0, false}, {"Page 3", "", 3, false}, {"Page 10", "scroll_limit", 5, false}, {"Page 10", "no_progress", 1, true},
	} {
		synctest.Test(t, func(t *testing.T) {
			d := &pagingDriver{stationary: tc.fixed}
			s := New(d)
			defer s.Close()
			if err := s.Share(t.Context(), "r", 42); err != nil {
				t.Fatal(err)
			}
			e := Executor{Session: s, Room: "r", Agent: "a", Share: s.State("r").ShareID}.Guarded()
			cmd := Command{Action: "screenshot", WindowID: 42, Observe: true}
			first, err := e.Do(t.Context(), cmd)
			if err != nil {
				t.Fatal(err)
			}
			next, err := e.Do(t.Context(), cmd)
			if err != nil || next.FrameRevision == first.FrameRevision {
				t.Fatal("AX handles carried over")
			}
			cmd.FrameRevision = next.FrameRevision
			if _, matched, err := e.WaitFor(t.Context(), cmd, Wait{Condition: "screen_changed", TimeoutMS: 150}); err != nil || matched {
				t.Fatalf("invalid visual change %v", err)
			}
			delta := -3
			frame, effects, stop, err := e.ScrollUntil(t.Context(), Command{Action: "scroll", WindowID: 42, DeltaY: &delta}, tc.label, Result{}, 10)
			if err != nil || stop != tc.stop || d.page != tc.count || len(effects) != tc.count || frame.FrameRevision == 0 {
				t.Fatalf("%+v: got %s %d %v", tc, stop, d.page, err)
			}
		})
	}
}

func TestDesktopEventLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var events []string
		s := NewWithEvents(&frameDriver{png: "image"}, func(room string) { events = append(events, room) })
		defer s.Close()
		if err := s.Share(t.Context(), "r", 0); err != nil {
			t.Fatal(err)
		}
		time.Sleep(9 * time.Minute)
		synctest.Wait()
		if len(events) != 2 || !s.DisplayState("r").IdleWarning {
			t.Fatal(events)
		}
		if _, err := s.Execute(t.Context(), "r", "a", Command{Action: "screenshot"}); err != nil {
			t.Fatal(err)
		}
		if len(events) != 3 || s.DisplayState("r").IdleWarning {
			t.Fatal(events)
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if len(events) != 5 || s.State("r").Shared {
			t.Fatal(events)
		}
		for _, v := range events {
			if v != "r" {
				t.Fatal(v)
			}
		}
	})
}
