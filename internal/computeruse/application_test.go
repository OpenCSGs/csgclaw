package computeruse

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDesktopSlidingIdleLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(&frameDriver{png: "frame"})
		defer s.Close()
		ctx := t.Context()
		id, err := s.ShareGrant(ctx, "r", 0, "", &Grant{Agent: "owner"})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.BindTurn("r", id, func() bool { return true }); err != nil {
			t.Fatal(err)
		}
		cmd := Command{Action: "screenshot"}
		for i := 0; i < 5; i++ {
			time.Sleep(9 * time.Minute)
			if !s.DisplayState("r").IdleWarning {
				t.Fatal("missing idle warning")
			}
			if _, err := s.Execute(ctx, "r", "owner", cmd); err != nil {
				t.Fatal(err)
			}
			if s.DisplayState("r").IdleWarning {
				t.Fatal("warning survived activity")
			}
		}
		time.Sleep(9 * time.Minute)
		if _, err := s.Execute(ctx, "r", "other", cmd); !errors.Is(err, ErrScope) {
			t.Fatal(err)
		}
		if !s.State("r").Shared {
			t.Fatal("expired during use")
		}
		time.Sleep(time.Minute)
		if s.State("r").Shared {
			t.Fatal("unauthorized calls or status polls renewed the grant")
		}
	})
}
