package computeruse

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

type blockingDriver struct {
	started chan struct{}
	finish  chan struct{}
}

func (d blockingDriver) Execute(ctx context.Context, cmd Command) ([]byte, error) {
	if cmd.Action != "key" {
		return []byte("frame"), nil
	}
	close(d.started)
	select {
	case <-d.finish:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestComputerUseStopDrainsActiveInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	driver := blockingDriver{started: make(chan struct{}), finish: make(chan struct{})}
	s := New(driver)
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot"}); err != nil {
		t.Fatal(err)
	}
	state := s.State("room")
	input := make(chan error, 1)
	go func() {
		_, err := s.Execute(ctx, "room", "agent", Command{Action: "key", Keys: []string{"tab"}})
		input <- err
	}()
	select {
	case <-driver.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if display := s.DisplayState("room"); !display.Operating || display.Agent != "agent" || display.ShareID != state.ShareID {
		t.Fatalf("missing live status: %+v", display)
	}
	if p, err := s.AgentView("room", state.ShareID, 0); err != nil || p.Running == nil || p.Running.Action != "key" || state.ExpiresAt <= time.Now().UnixMilli() {
		t.Fatalf("missing active action or expiry: %v", err)
	}
	stop := make(chan error, 1)
	go func() {
		err := s.Stop("room", "")
		stop <- err
	}()
	for s.transition.Load() == 0 && ctx.Err() == nil {
		runtime.Gosched()
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	select {
	case <-stop:
		t.Fatal("stop completed while input was still running")
	default:
	}
	if _, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot"}); !errors.Is(err, ErrHandoff) {
		t.Fatalf("execution during stop: %v", err)
	}
	close(driver.finish)
	if err := <-input; err != nil {
		t.Fatal(err)
	}
	if err := <-stop; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot"}); !errors.Is(err, ErrInactive) {
		t.Fatalf("agent execution after stop: %v", err)
	}
}

type frameDriver struct{ png string }

func (d *frameDriver) Execute(_ context.Context, cmd Command) ([]byte, error) {
	if cmd.Action == "screenshot" {
		return []byte(d.png), nil
	}
	return nil, nil
}

func TestComputerUseFrameRevisionTracksObservedImage(t *testing.T) {
	ctx := t.Context()
	driver := &frameDriver{png: "old frame"}
	s := New(driver)
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	capture := func(agent string) uint64 {
		t.Helper()
		frame, err := s.Execute(ctx, "room", agent, Command{Action: "screenshot"})
		if err != nil {
			t.Fatal(err)
		}
		return frame.FrameRevision
	}
	old := capture("agent")
	if old == 0 || capture("agent") != old {
		t.Fatal("unmodified frames should keep their revision")
	}
	if _, err := s.Execute(ctx, "room", "", Command{Action: "screenshot"}); !errors.Is(err, ErrScope) {
		t.Fatal("a viewer must not receive a revision usable for input")
	}
	driver.png = "new frame"
	fresh := capture("agent")
	if fresh == old {
		t.Fatal("a changed frame must have a new revision")
	}
	click := Command{Action: "click", FrameRevision: old}
	if _, err := s.Execute(ctx, "room", "agent", click); !errors.Is(err, ErrFrame) {
		t.Fatalf("click on an old frame: %v", err)
	}
	click.FrameRevision = fresh
	if _, err := s.Execute(ctx, "room", "other", click); !errors.Is(err, ErrFrame) {
		t.Fatalf("click on another agent's frame: %v", err)
	}
	if _, err := s.Execute(ctx, "room", "agent", click); err != nil {
		t.Fatalf("click on the latest frame: %v", err)
	}
}

type windowDriver struct {
	last Command
	gone bool
}

func (d *windowDriver) Execute(_ context.Context, command Command) ([]byte, error) {
	d.last = command
	if command.appName != nil {
		*command.appName = "备忘录"
	}
	if d.gone && command.WindowID != 0 {
		return nil, ErrWindowGone
	}
	if command.Action == "screenshot" && command.WindowID != 0 {
		return []byte("[10,20,300,200]\nimage"), nil
	}
	return []byte("image"), nil
}

func TestComputerUseWindowObservationBindsPointer(t *testing.T) {
	ctx := t.Context()
	driver := &windowDriver{}
	session := New(driver)
	if err := session.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	execute := func(command Command) (Result, error) {
		return session.Execute(ctx, "room", "agent", command)
	}
	frame, err := execute(Command{Action: "screenshot", WindowID: 42})
	if err != nil || frame.FrameRevision == 0 || string(frame.Data) != "image" {
		t.Fatalf("window screenshot: %+v, %v", frame, err)
	}
	click := Command{Action: "click", FrameRevision: frame.FrameRevision}
	if _, err := execute(click); !errors.Is(err, ErrFrame) {
		t.Fatalf("unbound click: %v", err)
	}
	click.WindowID = 43
	if _, err := execute(click); !errors.Is(err, ErrFrame) {
		t.Fatalf("click on the wrong window: %v", err)
	}
	if _, err := execute(Command{Action: "key", Keys: []string{"tab"}}); err == nil {
		t.Fatal("a window screenshot must not authorize global keyboard input")
	}
	click.WindowID = 42
	if _, err := execute(click); err != nil {
		t.Fatal(err)
	}
	bounds := driver.last.windowBounds
	if bounds == nil || *bounds != [4]int{10, 20, 300, 200} {
		t.Fatalf("driver did not receive the observed bounds: %v", bounds)
	}
}

func TestComputerUseClosedWindowRevokesShare(t *testing.T) {
	ctx := t.Context()
	driver := &windowDriver{}
	session := New(driver)
	if err := session.Share(ctx, "room", 42); err != nil {
		t.Fatal(err)
	}
	if session.State("room").App != "备忘录" {
		t.Fatal("missing application name")
	}
	binding := driver.last.windowBinding
	if driver.last.Action != "bind_window" || binding == "" {
		t.Fatal("sharing must bind the window instance")
	}
	observation, err := session.Execute(ctx, "room", "agent", Command{Action: "screenshot", WindowID: 42})
	if err != nil || string(observation.Data) != "image" || driver.last.WindowID != 42 || driver.last.windowBinding != binding {
		t.Fatalf("scoped agent preview: %+v %v", observation, err)
	}
	driver.gone = true
	if _, err := session.Execute(ctx, "room", "agent", Command{Action: "screenshot", WindowID: 42}); !errors.Is(err, ErrWindowGone) {
		t.Fatalf("closed window: %v", err)
	}
	driver.gone = false
	if session.State("room").Shared {
		t.Fatal("closed window share was retained")
	}
	if _, err := session.Execute(ctx, "room", "agent", Command{Action: "screenshot", WindowID: 42}); !errors.Is(err, ErrInactive) {
		t.Fatalf("replaced window inherited access: %v", err)
	}
}

func TestComputerUseReconnectCannotFollowReplacementShare(t *testing.T) {
	ctx := t.Context()
	s := New(&frameDriver{png: "frame"})
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	share := s.State("room").ShareID
	cmd := Command{Action: "screenshot", ExpectedShare: share}
	if err := s.Share(ctx, "room", 0); err != nil || s.State("room").ShareID != share {
		t.Fatalf("duplicate share should preserve its ID: %v", err)
	}
	if err := s.Stop("room", share); err != nil {
		t.Fatal(err)
	}
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "", cmd); !errors.Is(err, ErrShareChanged) {
		t.Fatalf("old watcher followed a replacement share: %v", err)
	}
	if err := s.Stop("room", share); !errors.Is(err, ErrShareChanged) || !s.State("room").Shared {
		t.Fatalf("an old watcher stopped a replacement share: %v", err)
	}

}

type lifecycleDriver struct {
	windowDriver
	closed chan struct{}
}

func (d *lifecycleDriver) Close() error {
	d.closed <- struct{}{}
	return nil
}

func TestComputerUseDesktopLifecycle(t *testing.T) {
	ctx := t.Context()
	d := &lifecycleDriver{closed: make(chan struct{}, 2)}
	s := New(d)

	if err := s.Share(ctx, "first", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Share(ctx, "other", 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("another room replaced the owned desktop: %v", err)
	}
	if err := s.Stop("first", s.State("first").ShareID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.closed:
	default:
		t.Fatal("desktop was not released after stopping")
	}
	if err := s.Share(ctx, "other", 0); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.sharedUntil = time.Now().Add(time.Millisecond)
	s.cleanupAfter(time.Millisecond)
	s.mu.Unlock()
	select {
	case <-d.closed:
	case <-time.After(time.Second):
		t.Fatal("desktop did not expire without new requests")
	}
	if s.State("other").Shared {
		t.Fatal("expired desktop was still published")
	}
}

func TestComputerUseRechecksAuthorizationInsideSessionLock(t *testing.T) {
	ctx := t.Context()
	s := New(&frameDriver{png: "frame"})
	t.Cleanup(s.Close)
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	revoked := errors.New("desktop access revoked")
	cmd := Command{Action: "screenshot"}
	result, err := s.ExecuteAuthorized(ctx, "room", "agent", cmd, func() error {
		if s.mu.TryLock() {
			s.mu.Unlock()
			t.Fatal("authorization ran before acquiring the session lock")
		}
		return revoked
	})
	if !errors.Is(err, revoked) || len(result.Data) != 0 || s.frameRevision != 0 {
		t.Fatalf("revoked request returned desktop data: %+v, %v", result, err)
	}
}

func TestComputerUseAgentsCanUseTheSameUnchangedFrame(t *testing.T) {
	ctx := t.Context()
	driver := &frameDriver{png: "first frame"}
	s := New(driver)
	t.Cleanup(s.Close)
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	capture := func(agent string) uint64 {
		t.Helper()
		frame, err := s.Execute(ctx, "room", agent, Command{Action: "screenshot"})
		if err != nil {
			t.Fatal(err)
		}
		return frame.FrameRevision
	}
	click := func(agent string, revision uint64) error {
		_, err := s.Execute(ctx, "room", agent, Command{Action: "click", FrameRevision: revision})
		return err
	}

	first := capture("agent-a")
	if second := capture("agent-b"); second != first {
		t.Fatalf("identical screenshots received different revisions: %d, %d", first, second)
	}
	if err := click("agent-c", first); !errors.Is(err, ErrFrame) {
		t.Fatalf("an Agent that did not observe the frame could use it: %v", err)
	}
	if err := click("agent-a", first); err != nil {
		t.Fatalf("another Agent's identical screenshot invalidated the frame: %v", err)
	}
	if err := click("agent-b", first); !errors.Is(err, ErrFrame) {
		t.Fatalf("frame remained valid after another Agent clicked: %v", err)
	}

	before := capture("agent-a")
	driver.png = "changed frame"
	after := capture("agent-b")
	if after == before {
		t.Fatal("changed desktop reused its revision")
	}
	if err := click("agent-a", before); !errors.Is(err, ErrFrame) {
		t.Fatalf("old screenshot remained valid after the desktop changed: %v", err)
	}
	if err := click("agent-a", after); !errors.Is(err, ErrFrame) {
		t.Fatalf("Agent could use a changed frame it never observed: %v", err)
	}
	if err := click("agent-b", after); err != nil {
		t.Fatalf("latest screenshot was rejected: %v", err)
	}
}

func TestAgentViewIsScopedAndDoesNotCaptureViewer(t *testing.T) {
	s := New(blockingDriver{})
	defer s.Close()
	ctx := t.Context()
	id, err := s.ShareSelected(ctx, "room", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.AgentView("room", id, 0); err != nil || len(p.Image) != 0 {
		t.Fatal("share check leaked into preview")
	}
	frame, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Execute(ctx, "room", "agent", Command{Action: "click", X: 10, Y: 20, FrameRevision: frame.FrameRevision}); err != nil {
		t.Fatal(err)
	}
	p, err := s.AgentView("room", id, 0)
	if err != nil || string(p.Image) != "frame" || len(p.Actions) != 2 || p.Actions[1].Point == nil || *p.Actions[1].Point != [2]int{10, 20} {
		t.Fatalf("unexpected preview: %+v %v", p, err)
	}
	if p, err := s.AgentView("room", id, p.Revision); err != nil || p.Image != nil || len(p.Actions) != 2 {
		t.Fatal("unchanged frame should only send actions")
	}
	if _, err = s.AgentView("other", id, 0); !errors.Is(err, ErrInactive) {
		t.Fatal("wrong room")
	}
	if _, err = s.AgentView("room", "stale", 0); !errors.Is(err, ErrShareChanged) {
		t.Fatal("wrong share")
	}
	if err = s.Stop("room", id); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AgentView("room", id, 0); !errors.Is(err, ErrInactive) {
		t.Fatal("stopped preview accessible")
	}
}

type failureDriver struct{ calls int }

func (d *failureDriver) Execute(_ context.Context, c Command) ([]byte, error) {
	if c.Action == "type" {
		d.calls++
		return nil, ErrInputPermission
	}
	return []byte("image"), nil
}
func TestComputerUseFailureFeedback(t *testing.T) {
	d := &failureDriver{}
	s := New(d)
	defer s.Close()
	ctx := t.Context()
	id, err := s.ShareSelected(ctx, "room", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Execute(ctx, "room", "agent", Command{Action: "type", Text: "private"}); err == nil {
			t.Fatal("expected rejection")
		}
	}
	p, err := s.AgentView("room", id, 0)
	if err != nil || len(p.Actions) != 5 || d.calls != 3 || p.Actions[2].Failure != "input" || p.Actions[4].Failure != "paused" {
		t.Fatalf("unexpected history: %+v %v", p.Actions, err)
	}
	s.failures.until = time.Now().Add(-time.Second)
	if _, err := s.Execute(ctx, "room", "agent", Command{Action: "type", Text: "private"}); !errors.Is(err, ErrInputPermission) || d.calls != 4 {
		t.Fatal("cooldown did not expire")
	}
}

func TestDesktopProgressChecksImageAfterClick(t *testing.T) {
	d := &frameDriver{png: "first"}
	s := New(d)
	defer s.Close()
	ctx := t.Context()
	share, err := s.ShareSelected(ctx, "room", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	run := func(c Command) Result {
		t.Helper()
		r, err := s.Execute(ctx, "room", "agent", c)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	shot := Command{Action: "screenshot"}
	for i := 1; i <= 3; i++ {
		if got := run(shot).Hint; (got != "") != (i == 3) {
			t.Fatalf("frame %d: %s", i, got)
		}
	}
	d.png = "next"
	frame := run(shot)
	if frame.Hint != "" {
		t.Fatal("changed frame was flagged")
	}
	for i := 1; i <= 3; i++ {
		run(Command{Action: "click", FrameRevision: frame.FrameRevision, X: 2, Y: 3})
		frame = run(shot)
		p, err := s.AgentView("room", share, 0)
		if err != nil || p.Marker == nil || *p.Marker.Point != [2]int{2, 3} || (p.Warning == "click") != (i == 3) {
			t.Fatalf("click %d: %+v", i, p)
		}
	}
	d.png = "changed"
	run(shot)
	if p, _ := s.AgentView("room", share, 0); p.Marker != nil || p.Warning != "" {
		t.Fatal("stale marker or warning")
	}
}

func TestAgentViewRejectsEndedTurnDuringInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	driver := blockingDriver{started: make(chan struct{}), finish: make(chan struct{})}
	s := New(driver)
	defer s.Close()
	defer close(driver.finish)
	id, err := s.ShareSelected(ctx, "room", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	var ended atomic.Bool
	if err := s.BindTurn("room", id, func() bool { return !ended.Load() }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot"}); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = s.Execute(ctx, "room", "agent", Command{Action: "key", Keys: []string{"tab"}}) }()
	select {
	case <-driver.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if p, err := s.AgentView("room", id, 0); err != nil || len(p.Image) == 0 {
		t.Fatalf("missing live preview: %v", err)
	}
	ended.Store(true)
	if p, err := s.AgentView("room", id, 0); !errors.Is(err, ErrInactive) || len(p.Image) != 0 || p.Running != nil {
		t.Fatalf("preview after turn ended: %v, %d bytes", err, len(p.Image))
	}
	if ctx.Err() != nil {
		t.Fatal("preview blocked behind driver")
	}
}

func TestFollowUpCapture(t *testing.T) {
	ctx := t.Context()
	d := &frameDriver{png: "first"}
	s := New(d)
	defer s.Close()
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	frame, err := s.Execute(ctx, "room", "agent", Command{Action: "screenshot", NativeResolution: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range []bool{false, true} {
		input := Command{Action: "click", FrameRevision: frame.FrameRevision, ExpectedShare: s.State("room").ShareID}
		result, err := s.Execute(ctx, "room", "agent", input)
		if err != nil {
			t.Fatal(err)
		}
		next := result.FollowUpCapture(input)
		if !next.NativeResolution || next.ExpectedShare != input.ExpectedShare {
			t.Fatal("lost capture scope")
		}
		if changed {
			d.png = "second"
		}
		frame, err = s.Execute(ctx, "room", "agent", next)
		if err != nil || frame.ScreenChanged == nil || *frame.ScreenChanged != changed || frame.Unchanged == changed || frame.FrameRevision <= input.FrameRevision {
			t.Fatalf("bad follow-up: %+v %v", frame, err)
		}
		if _, err := s.Execute(ctx, "room", "agent", input); !errors.Is(err, ErrFrame) {
			t.Fatal("old revision accepted")
		}
	}
}
