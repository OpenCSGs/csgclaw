package api

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"
	"time"

	"csgclaw/internal/computeruse"
	"csgclaw/internal/im"
)

// Synthetic PNGs change on each action. Measure actual MCP traffic and
// driver calls independently. No model, network provider or real input.
type desktopBenchmarkDriver struct {
	frames           [][]byte
	inputs, captures int
}

func (d *desktopBenchmarkDriver) Execute(_ context.Context, c computeruse.Command) ([]byte, error) {
	switch c.Action {
	case "bind_window":
		return []byte("fixture"), nil
	case "screenshot":
		d.captures++
		return d.frames[d.inputs%len(d.frames)], nil
	default:
		d.inputs++
	}
	return nil, nil
}

func TestDesktopRoundTripBenchmark(t *testing.T) {
	for _, batch := range []bool{false, true} {
		name := "single"
		if batch {
			name = "run"
		}
		t.Run(name, func(t *testing.T) {
			h := newAppTaskTestHandler(t)
			d := &desktopBenchmarkDriver{}
			for i := 0; i < 2; i++ {
				img := image.NewRGBA(image.Rect(0, 0, 800, 480))
				for x := range img.Pix {
					img.Pix[x] = byte(x/4 + i)
				}
				var b bytes.Buffer
				b.WriteString("[0,0,800,480]\n")
				if err := png.Encode(&b, img); err != nil {
					t.Fatal(err)
				}
				d.frames = append(d.frames, b.Bytes())
			}
			s := computeruse.New(d)
			defer s.Close()
			h.computerUseOnce.Do(func() { h.computerUseSession = s })
			room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Benchmark", CreatorID: "admin", MemberIDs: []string{"dev"}})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Share(t.Context(), room.ID, 42); err != nil {
				t.Fatal(err)
			}
			registerDesktopFixture(h, room.ID, "agent-dev")
			client := taskMCPClient(t, h, "agent-dev")
			var calls, images, imageBytes int
			var revision any
			call := func(args map[string]any) {
				t.Helper()
				args["room_id"], args["window_id"] = room.ID, 42
				if revision != nil {
					args["frame_revision"] = revision
				}
				var result map[string]any
				callTaskTool(t, client, "computer_use", args, &result)
				if result["stopped"] == true || result["frame_revision"] == nil {
					t.Fatal(result)
				}
				revision = result["frame_revision"]
				calls++
				if n := int(result["image_bytes"].(float64)); n > 0 {
					images++
					imageBytes += n
				}
			}
			start := time.Now()
			var steps []map[string]any
			for i := 0; i < 10; i++ {
				steps = append(steps, map[string]any{"action": "key", "keys": []string{"down"}})
			}
			if batch {
				call(map[string]any{"action": "run", "steps": steps})
			} else {
				call(map[string]any{"action": "observe"})
				for _, step := range steps {
					call(step)
				}
			}
			t.Logf("MCP calls=%d inputs=%d captures=%d returned images=%d bytes=%d elapsed=%v", calls, d.inputs, d.captures, images, imageBytes, time.Since(start))
			if d.inputs != 10 || d.captures != 11 || images != calls || batch && calls != 1 || !batch && calls != 11 {
				t.Fatal("navigation or observation budget changed")
			}
		})
	}
}

func TestDesktopNavigationRef(t *testing.T) {
	yes := true
	field := computeruse.Element{Label: "Search", Role: "AXSearchField", Enabled: &yes, Ref: 2}
	if desktopNavigationRef([]computeruse.Element{field}, "Search") != 2 {
		t.Fatal("lost target")
	}
	if desktopNavigationRef([]computeruse.Element{field, field}, "Search") != 0 {
		t.Fatal("ambiguous label")
	}
	field.Role = "AXButton"
	if desktopNavigationRef([]computeruse.Element{field}, "Search") != 0 {
		t.Fatal("unrestricted click")
	}
}
