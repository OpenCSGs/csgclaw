package computeruse

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestAdaptiveRegion(t *testing.T) {
	var o stabilityObserver
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	start := time.Now()
	for i, want := range []time.Duration{0, time.Second, 0} {
		if i > 0 {
			img.Pix[(2-i)*4+3] = 255
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		frame := Result{Data: buf.Bytes(), FrameRevision: uint64(i + 1), Width: 2, Height: 1}
		if got, err := o.sample(start.Add(time.Duration(i)*time.Second), frame, []int{0, 0, 1, 1}); err != nil || got != want {
			t.Fatalf("sample %d: %v %v", i, got, err)
		}
	}
	if _, err := o.sample(start, Result{FrameRevision: 4, Width: 2, Height: 1}, []int{1, 0, 2, 1}); err == nil {
		t.Fatal("accepted invalid region")
	}
}

type slowSampleDriver struct{ block atomic.Bool }

func (d *slowSampleDriver) Execute(ctx context.Context, cmd Command) ([]byte, error) {
	if d.block.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []byte("frame"), nil
}

func TestAdaptiveTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &slowSampleDriver{}
		s := New(d)
		defer s.Close()
		if err := s.Share(t.Context(), "r", 0); err != nil {
			t.Fatal(err)
		}
		e := Executor{Session: s, Room: "r", Agent: "a", Share: s.State("r").ShareID}
		time.AfterFunc(time.Millisecond, func() { d.block.Store(true) })
		frame, matched, err := e.WaitFor(t.Context(), Command{Action: "screenshot"}, Wait{Condition: "screen_stable", TimeoutMS: 200})
		if err != nil || matched || frame.FrameRevision == 0 || string(frame.Data) != "frame" {
			t.Fatalf("timeout: %v %v %v", frame, matched, err)
		}
	})
}
