package computeruse

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestWindowElementProjection(t *testing.T) {
	var tree windowTree
	if err := json.Unmarshal([]byte(`{"snapshot_id":"s12345678","ui_tree_revision":9,"elements":[
	{"role":"AXButton","label":"Save","value":"private","element_token":"s12345678:4","enabled":true},
	{"role":"AXButton","label":"stale","element_token":"s00000000:4"},
	{"role":"AXSecureTextField","label":"password","element_token":"s12345678:5"}]}`), &tree); err != nil {
		t.Fatal(err)
	}
	els, tokens := tree.controls()
	data, _ := json.Marshal(els)
	if len(els) != 1 || tokens[0] != "s12345678:4" || els[0].Ref != 1 || strings.Contains(string(data), "private") || strings.Contains(string(data), "s123") {
		t.Fatalf("bad projection %s", data)
	}
	tree.Revision = nil
	if els, _ := tree.controls(); len(els) > 0 {
		t.Fatal("accepted missing revision")
	}
	for _, cmd := range []Command{{Action: "click", Ref: 1}, {Action: "key", WindowID: 42, Ref: 1}, {Action: "click", WindowID: 42, Ref: 1, X: 1}} {
		if cmd.Validate() == nil {
			t.Fatal("mixed ref targeting")
		}
	}
}

func TestDesktopWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		d := &frameDriver{png: "frame"}
		s := New(d)
		defer s.Close()
		if err := s.Share(ctx, "r", 0); err != nil {
			t.Fatal(err)
		}
		e := Executor{Session: s, Room: "r", Agent: "a", Share: s.State("r").ShareID}
		cmd := Command{Action: "screenshot"}
		start := time.Now()
		frame, matched, err := e.WaitFor(ctx, cmd, Wait{Condition: "screen_stable"})
		if err != nil || !matched || time.Since(start) < 250*time.Millisecond {
			t.Fatalf("unstable: %v", err)
		}
		cmd.FrameRevision = frame.FrameRevision
		wait := Wait{Condition: "screen_changed", TimeoutMS: 300}
		if _, matched, err = e.WaitFor(ctx, cmd, wait); err != nil || matched {
			t.Fatal("unchanged frame matched")
		}
		d.png = "changed"
		if _, matched, err = e.WaitFor(ctx, cmd, wait); err != nil || !matched {
			t.Fatal("missed change")
		}
		done, err := e.ShareDone()
		if err != nil {
			t.Fatal(err)
		}
		go func() { time.Sleep(50 * time.Millisecond); _ = s.Stop("r", e.Share) }()
		_, _, err = e.WaitFor(ctx, cmd, Wait{Condition: "screen_stable"})
		if !errors.Is(err, ErrInactive) {
			t.Fatal(err)
		}
		select {
		case <-done:
		default:
			t.Fatal("revocation lost")
		}
	})
}

func TestDesktopExecutorReauthorizesSamples(t *testing.T) {
	d := &frameDriver{png: "frame"}
	s := New(d)
	defer s.Close()
	if err := s.Share(t.Context(), "r", 0); err != nil {
		t.Fatal(err)
	}
	calls := 0
	e := Executor{Session: s, Room: "r", Agent: "a", Share: s.State("r").ShareID, Authorize: func() error {
		calls++
		if calls > 1 {
			return ErrScope
		}
		return nil
	}}
	if _, _, err := e.WaitFor(t.Context(), Command{}, Wait{Condition: "screen_stable"}); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
}

func TestGuardedPlanStopsOnInterleaving(t *testing.T) {
	ctx := t.Context()
	s := New(&frameDriver{png: "frame"})
	defer s.Close()
	if err := s.Share(ctx, "r", 0); err != nil {
		t.Fatal(err)
	}
	e := Executor{Session: s, Room: "r", Agent: "a", Share: s.State("r").ShareID}
	plan := e.Guarded()
	shot := Command{Action: "screenshot"}
	frame, err := plan.Do(ctx, shot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Do(ctx, Command{Action: "click", FrameRevision: frame.FrameRevision}); err != nil {
		t.Fatal(err)
	}
	if _, err = plan.Do(ctx, shot); !errors.Is(err, ErrFrame) {
		t.Fatalf("plan continued: %v", err)
	}
}

func BenchmarkDesktopStableObservation(b *testing.B) {
	s := New(&frameDriver{png: strings.Repeat("x", 1<<20)})
	defer s.Close()
	if err := s.Share(b.Context(), "r", 0); err != nil {
		b.Fatal(err)
	}
	e := Executor{Session: s, Room: "r", Agent: "a", Share: s.State("r").ShareID}
	cmd := Command{Action: "screenshot"}
	b.ReportAllocs()
	for b.Loop() {
		frame, err := e.Do(b.Context(), cmd)
		if err != nil {
			b.Fatal(err)
		}
		cmd.FrameRevision = frame.FrameRevision
	}
}

type waitWindowDriver struct{ failure error }

func (d waitWindowDriver) Execute(_ context.Context, c Command) ([]byte, error) {
	if c.Action == "bind_window" {
		return []byte("selection"), nil
	}
	return nil, d.failure
}

func TestDesktopWaitWindowClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		closed  bool
	}{
		{"title changed", ErrWindowGone, false},
		{"owner changed", cuaError("window_owner_pid_mismatch"), false},
		{"closed", cuaError("window_not_found"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(waitWindowDriver{tc.failure})
			defer s.Close()
			if err := s.Share(t.Context(), "room", 42); err != nil {
				t.Fatal(err)
			}
			e := Executor{Session: s, Room: "room", Agent: "agent", Share: s.State("room").ShareID}
			_, matched, err := e.WaitFor(t.Context(), Command{WindowID: 42}, Wait{Condition: "window_closed"})
			if matched != tc.closed || tc.closed && err != nil || !tc.closed && !errors.Is(err, ErrWindowGone) || s.State("room").Shared {
				t.Fatalf("matched=%v err=%v shared=%v", matched, err, s.State("room").Shared)
			}
		})
	}
}
