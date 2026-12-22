package computeruse

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"testing"
)

func TestNormalizedGesture(t *testing.T) {
	c := Command{Action: "drag", CoordinateSpace: "normalized", X: 500, Y: 250, ToX: 1000, ToY: 1000}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := c.resolvePoint(1920, 1080); err != nil || c.X != 960 || c.Y != 270 || c.ToX != 1919 || c.ToY != 1079 {
		t.Fatalf("conversion failed %+v %v", c, err)
	}
	for _, cmd := range []Command{
		{Action: "click", CoordinateSpace: "normalized", X: 1001},
		{Action: "drag", CoordinateSpace: "normalized", ToY: -1},
		{Action: "scroll", CoordinateSpace: "normalized", Y: -3},
		{Action: "click", CoordinateSpace: "points"},
		{Action: "type", CoordinateSpace: "normalized"},
	} {
		if cmd.Validate() == nil {
			t.Fatalf("invalid command accepted: %+v", cmd)
		}
	}
}

func TestObservationReuseAndMarker(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 200, 120))); err != nil {
		t.Fatal(err)
	}
	s := New(&frameDriver{png: buf.String()})
	defer s.Close()
	ctx := t.Context()
	if err := s.Share(ctx, "room", 0); err != nil {
		t.Fatal(err)
	}
	shot := func(agent string, rev uint64, skip bool) Result {
		t.Helper()
		r, err := s.Execute(ctx, "room", agent, Command{Action: "screenshot", FrameRevision: rev})
		if err != nil || r.Unchanged != skip || r.Width != 200 || r.Height != 120 {
			t.Fatalf("reuse %t %v", r.Unchanged, err)
		}
		return r
	}
	rev := shot("a", 0, false).FrameRevision
	shot("a", rev, true)
	shot("b", rev, false)
	shot("a", 0, false)
	if stats := s.preview.Stats; stats.Screenshots != 4 || stats.Repeated != 3 || stats.Omitted != 1 || stats.ImageBytes != uint64(3*buf.Len()) {
		t.Fatalf("unexpected image accounting: %+v", stats)
	}
	c := Command{Action: "double_click", CoordinateSpace: "normalized", X: 500, Y: 250, FrameRevision: rev}
	if _, err := s.Execute(ctx, "room", "a", c); err != nil {
		t.Fatal(err)
	}
	if s.preview.Marker == nil || *s.preview.Marker.Point != [2]int{100, 30} {
		t.Fatal("marker not in PNG pixels")
	}
	shot("a", rev, false)
	if _, err := s.Execute(ctx, "room", "a", c); !errors.Is(err, ErrFrame) {
		t.Fatal("accepted stale normalized gesture")
	}
}

func TestWindowTypeRequiresCurrentObservation(t *testing.T) {
	s := New(&windowDriver{})
	defer s.Close()
	ctx := t.Context()
	if err := s.Share(ctx, "room", 42); err != nil {
		t.Fatal(err)
	}
	r, err := s.Execute(ctx, "room", "a", Command{Action: "screenshot", WindowID: 42})
	if err != nil {
		t.Fatal(err)
	}
	c := Command{Action: "type", Text: "test", WindowID: 42, Foreground: true, FrameRevision: r.FrameRevision}
	if _, err := s.Execute(ctx, "room", "a", c); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	c.Foreground = false
	if _, err := s.Execute(ctx, "room", "a", c); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, "room", "a", c); !errors.Is(err, ErrFrame) {
		t.Fatal(err)
	}
}
