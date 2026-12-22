package computeruse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Opt in only on an interactive test desktop. Never use an existing profile
// or issue input unless the foreground window belongs to the fixture process.
func TestCuaChromeGestures(t *testing.T) {
	chrome := os.Getenv("CSGCLAW_TEST_CHROME")
	driver := os.Getenv("CSGCLAW_TEST_CUA_DRIVER")
	if chrome == "" || driver == "" {
		t.Skip("set CSGCLAW_TEST_CHROME and CSGCLAW_TEST_CUA_DRIVER for real macOS input")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	dragCtx, cancelDrag := context.WithCancel(ctx)
	defer cancelDrag()
	events := make(chan string, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, gesturePage)
			return
		}
		if r.Method == "POST" {
			if r.URL.Path == "/cancel" {
				cancelDrag()
			}
			select {
			case events <- r.URL.Path:
			default:
			}
		}
	}))
	defer server.Close()
	wait := func(want string) {
		t.Helper()
		timeout := time.NewTimer(3 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case got := <-events:
				if got == want {
					t.Log("verified", got)
					return
				}
			case <-timeout.C:
				t.Fatal("missing DOM event", want)
			}
		}
	}
	browser := exec.CommandContext(ctx, chrome, "--user-data-dir="+t.TempDir(), "--no-first-run", "--disable-sync", "--no-default-browser-check", "--disable-background-networking", "--window-size=820,680", "--app="+server.URL)
	if err := browser.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = browser.Process.Signal(syscall.SIGTERM); _ = browser.Wait() }()
	d := FindCuaDriver(driver)
	if d == nil {
		t.Fatal("driver unavailable")
	}
	s := New(d)
	defer s.Close()
	wait("/ready")
	time.Sleep(time.Second)
	if err := s.Share(ctx, "test", 0); err != nil {
		t.Fatal(err)
	}
	var id uint32
	listed, err := s.Execute(ctx, "test", "agent", Command{Action: "list_windows"})
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		ID        uint32
		Title     string
		App       string
		Bounds    [4]int
		Frontmost bool
		AppActive bool `json:"app_active"`
	}
	if err := json.Unmarshal(listed.Data, &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if strings.Contains(row.Title, "CSG gesture fixture") && d.windows[row.ID].PID == uint32(browser.Process.Pid) {
			if !row.Frontmost || !row.AppActive || row.App == "" || row.Bounds[2] < 1 {
				t.Fatal("missing active window metadata")
			}
			id = row.ID
		}
	}
	if id == 0 {
		t.Fatal("fixture missing")
	}
	checkFront := func() {
		t.Helper()
		if err := d.list(ctx); err != nil || d.windows[id].PID != uint32(browser.Process.Pid) || d.frontWindow() != d.windows[id].cuaWindowKey {
			t.Fatal("fixture lost focus or stable id")
		}
	}
	do := func(c Command) Result {
		t.Helper()
		checkFront()
		c.WindowID = id
		r, err := s.Execute(ctx, "test", "agent", c)
		if err != nil {
			t.Fatalf("%s: %v", c.Action, err)
		}
		return r
	}
	// Locate colored fixture controls in the actual PNG, independent of Retina
	// scale, browser chrome and window placement.
	locate := func(action string, red, green, blue int) Command {
		t.Helper()
		f := do(Command{Action: "screenshot"})
		im, err := png.Decode(bytes.NewReader(f.Data))
		if err != nil {
			t.Fatal(err)
		}
		var sx, sy, n int
		matches := func(v uint32, want int) bool { diff := int(v>>8) - want; return diff >= -4 && diff <= 4 }
		for y := 0; y < f.Height; y += 3 {
			for x := 0; x < f.Width; x += 3 {
				r, g, b, _ := im.At(x, y).RGBA()
				if matches(r, red) && matches(g, green) && matches(b, blue) {
					sx += x
					sy += y
					n++
				}
			}
		}
		if n < 350 {
			t.Fatalf("missing %s target", action)
		}
		return Command{Action: action, CoordinateSpace: "normalized", X: sx * 1000 / n / f.Width, Y: sy * 1000 / n / f.Height, FrameRevision: f.FrameRevision}
	}
	do(locate("double_click", 19, 179, 121))
	wait("/double")
	time.Sleep(300 * time.Millisecond)
	c := locate("drag", 238, 112, 29)
	if !strings.Contains(d.windows[id].Title, "updated") {
		t.Fatal("title did not change")
	}
	c.ToX, c.ToY = c.X+240, c.Y
	do(c)
	wait("/drag")
	do(locate("click", 168, 91, 235))
	wait("/focus")
	f := do(Command{Action: "screenshot"})
	do(Command{Action: "type", Text: "CSG中文42", FrameRevision: f.FrameRevision})
	wait("/typed")
	c = locate("drag", 168, 91, 235)
	c.X -= 160
	c.ToX, c.ToY = c.X+210, c.Y
	do(c)
	wait("/selection")
	c = locate("drag", 7, 159, 201)
	c.ToX, c.ToY = c.X+120, c.Y
	do(c)
	wait("/slider")
	// Cancel after mouse-down. The driver must still drain the release.
	c = locate("drag", 238, 112, 29)
	c.WindowID = id
	c.ToX, c.ToY = c.X+140, c.Y
	checkFront()
	if _, err := s.Execute(dragCtx, "test", "agent", c); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel during drag: %v", err)
	}
	wait("/released")
	c = locate("scroll", 19, 179, 121)
	delta := -6
	c.DeltaY = &delta
	do(c)
	wait("/scroll")
}

const gesturePage = `<!doctype html><title>CSG gesture fixture</title>
<style>body{height:2100px;margin:0}button,input,div{display:block;border:0;width:300px;height:74px;margin:28px auto}button{background:#13b379}input{background:#a85beb;font-size:22px}#level{appearance:none;background:#079fc9}div{background:#ee701d;user-select:none;touch-action:none}</style>
<button>Double click</button><div id="pad">Drag right</div><input id="field"><input type="range" id="level" value="50">
<script>
const emit=event=>fetch('/'+event,{method:'POST'});
document.querySelector('button').ondblclick=()=>{document.title='CSG gesture fixture updated';emit('double')};
let start, moved=false, drags=0;
pad.onpointerdown=e=>{start=e.clientX;moved=false;pad.setPointerCapture(e.pointerId);if(++drags===2)emit("cancel")};
pad.onpointermove=e=>{if(e.buttons===1&&e.clientX-start>70)moved=true};
pad.onpointerup=e=>{if(moved&&e.clientX-start>70&&e.buttons===0)emit(drags===1?'drag':'released')};
field.onfocus=()=>emit('focus');
field.oninput=()=>{if(field.value==='CSG中文42')emit('typed')};
field.onmouseup=()=>{if(field.selectionEnd>field.selectionStart)emit('selection')};
level.onchange=()=>{if(level.valueAsNumber>65)emit('slider')};
onscroll=()=>{if(scrollY>0)emit('scroll')};
emit('ready');
</script>`
