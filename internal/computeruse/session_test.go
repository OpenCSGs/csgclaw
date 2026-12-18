package computeruse

import (
	"context"
	"errors"
	"runtime"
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

func TestComputerUseTakeoverDrainsActiveInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	driver := blockingDriver{started: make(chan struct{}), finish: make(chan struct{})}
	s := New(driver)
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "", "agent", Command{Action: "screenshot"}); err != nil {
		t.Fatal(err)
	}
	input := make(chan error, 1)
	go func() {
		_, err := s.Execute(ctx, "room", "", "agent", Command{Action: "key", Keys: []string{"tab"}})
		input <- err
	}()
	select {
	case <-driver.started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	takeover := make(chan error, 1)
	go func() {
		_, err := s.Take("room", "")
		takeover <- err
	}()
	for s.transition.Load() == 0 && ctx.Err() == nil {
		runtime.Gosched()
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	select {
	case <-takeover:
		t.Fatal("takeover completed while input was still running")
	default:
	}
	if _, err := s.Execute(ctx, "room", "", "agent", Command{Action: "screenshot"}); !errors.Is(err, ErrHandoff) {
		t.Fatalf("execution during takeover: %v", err)
	}
	close(driver.finish)
	if err := <-input; err != nil {
		t.Fatal(err)
	}
	if err := <-takeover; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "", "agent", Command{Action: "screenshot"}); !errors.Is(err, ErrControl) {
		t.Fatalf("agent execution after takeover: %v", err)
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
		frame, err := s.Execute(ctx, "room", "", agent, Command{Action: "screenshot"})
		if err != nil {
			t.Fatal(err)
		}
		return frame.FrameRevision
	}
	old := capture("agent")
	if old == 0 || capture("agent") != old {
		t.Fatal("unmodified frames should keep their revision")
	}
	if capture("") != 0 {
		t.Fatal("a viewer must not receive a revision usable for input")
	}
	driver.png = "new frame"
	fresh := capture("agent")
	if fresh == old {
		t.Fatal("a changed frame must have a new revision")
	}
	click := Command{Action: "click", FrameRevision: old}
	if _, err := s.Execute(ctx, "room", "", "agent", click); !errors.Is(err, ErrFrame) {
		t.Fatalf("click on an old frame: %v", err)
	}
	click.FrameRevision = fresh
	if _, err := s.Execute(ctx, "room", "", "other", click); !errors.Is(err, ErrFrame) {
		t.Fatalf("click on another agent's frame: %v", err)
	}
	if _, err := s.Execute(ctx, "room", "", "agent", click); err != nil {
		t.Fatalf("click on the latest frame: %v", err)
	}
}

type windowDriver struct {
	last Command
	gone bool
}

func (d *windowDriver) Execute(_ context.Context, command Command) ([]byte, error) {
	d.last = command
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
		return session.Execute(ctx, "room", "", "agent", command)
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
	binding := driver.last.windowBinding
	if driver.last.Action != "bind_window" || binding == "" {
		t.Fatal("sharing must bind the window instance")
	}
	observation, err := session.Execute(ctx, "room", "", "", Command{Action: "screenshot"})
	if err != nil || string(observation.Data) != "image" || driver.last.WindowID != 42 || driver.last.windowBinding != binding {
		t.Fatalf("scoped operator preview: %+v %v", observation, err)
	}
	driver.gone = true
	if _, err := session.Execute(ctx, "room", "", "agent", Command{Action: "screenshot", WindowID: 42}); !errors.Is(err, ErrWindowGone) {
		t.Fatalf("closed window: %v", err)
	}
	driver.gone = false
	if session.State("room").Shared {
		t.Fatal("closed window share was retained")
	}
	if _, err := session.Execute(ctx, "room", "", "agent", Command{Action: "screenshot", WindowID: 42}); !errors.Is(err, ErrInactive) {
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
	token, err := s.Take("room", share)
	if err != nil || share == "" {
		t.Fatalf("take control: %v", err)
	}
	cmd := Command{Action: "screenshot", ExpectedShare: share}
	for range 2 {
		frame, err := s.Execute(ctx, "room", token, "", cmd)
		if err != nil || !frame.UserControlled || frame.FrameRevision == 0 {
			t.Fatalf("controller should be able to reconnect: %+v %v", frame, err)
		}
	}
	viewer, err := s.Execute(ctx, "room", "", "", cmd)
	if err != nil || !viewer.UserControlled || viewer.FrameRevision != 0 {
		t.Fatalf("watcher should see control ownership without gaining input: %+v %v", viewer, err)
	}

	s.mu.Lock()
	s.controlUntil = time.Now().Add(-time.Second)
	s.mu.Unlock()
	if _, err := s.Execute(ctx, "room", token, "", cmd); !errors.Is(err, ErrControl) {
		t.Fatalf("expired lease should require takeover: %v", err)
	}
	viewer, err = s.Execute(ctx, "room", "", "", cmd)
	if err != nil || viewer.UserControlled {
		t.Fatalf("expired lease should leave the same share available to watch: %+v %v", viewer, err)
	}

	if err := s.Share(ctx, "room", 0); err != nil || s.State("room").ShareID != share {
		t.Fatalf("duplicate share should preserve its ID: %v", err)
	}
	if err := s.Stop("room", share); err != nil {
		t.Fatal(err)
	}
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "", "", cmd); !errors.Is(err, ErrShareChanged) {
		t.Fatalf("old watcher followed a replacement share: %v", err)
	}
	if err := s.Stop("room", share); !errors.Is(err, ErrShareChanged) || !s.State("room").Shared {
		t.Fatalf("an old watcher stopped a replacement share: %v", err)
	}
	if _, err := s.Take("room", share); !errors.Is(err, ErrShareChanged) {
		t.Fatalf("an old watcher took a replacement share: %v", err)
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
	result, err := s.ExecuteAuthorized(ctx, "room", "", "agent", cmd, func() error {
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
		frame, err := s.Execute(ctx, "room", "", agent, Command{Action: "screenshot"})
		if err != nil {
			t.Fatal(err)
		}
		return frame.FrameRevision
	}
	click := func(agent string, revision uint64) error {
		_, err := s.Execute(ctx, "room", "", agent, Command{Action: "click", FrameRevision: revision})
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

func TestComputerUseControlRenewalPreservesObservedFrame(t *testing.T) {
	ctx := t.Context()
	driver := &windowDriver{}
	session := New(driver)
	t.Cleanup(session.Close)
	if err := session.Share(ctx, "room", 42); err != nil {
		t.Fatal(err)
	}
	shareID := session.State("room").ShareID
	token, err := session.Take("room", shareID)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := session.Execute(ctx, "room", token, "", Command{Action: "screenshot"})
	if err != nil {
		t.Fatal(err)
	}
	session.mu.Lock()
	originalExpiry := time.Now().Add(5 * time.Second)
	session.controlUntil = originalExpiry
	session.mu.Unlock()
	if err := session.RenewControl("room", token, "old-share"); !errors.Is(err, ErrShareChanged) {
		t.Fatalf("renewed another share: %v", err)
	}
	if err := session.RenewControl("room", "wrong-token", shareID); !errors.Is(err, ErrControl) {
		t.Fatalf("renewed another operator: %v", err)
	}
	if !session.controlUntil.Equal(originalExpiry) {
		t.Fatal("invalid renewal extended the lease")
	}
	if err := session.RenewControl("room", token, shareID); err != nil {
		t.Fatalf("valid renewal failed: %v", err)
	}
	if !session.controlUntil.After(originalExpiry) || driver.last.Action != "screenshot" {
		t.Fatal("renewal did not extend the lease, or captured an extra frame")
	}
	if _, err := session.Execute(ctx, "room", token, "", Command{Action: "drag", FrameRevision: frame.FrameRevision, ToX: 10, ToY: 10}); err != nil {
		t.Fatalf("renewal invalidated the frame used by drag: %v", err)
	}
	session.mu.Lock()
	session.controlUntil = time.Now().Add(-time.Second)
	session.mu.Unlock()
	if err := session.RenewControl("room", token, shareID); !errors.Is(err, ErrControl) {
		t.Fatalf("renewal resurrected an expired lease: %v", err)
	}
}
