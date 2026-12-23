package api

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/browser"
	"csgclaw/internal/im"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/gorilla/websocket"
)

func TestBrowserScreencastReconnect(t *testing.T) {
	if _, ok := launcher.LookPath(); !ok && os.Getenv("CSGCLAW_BROWSER_BIN") == "" {
		t.Skip("Chromium unavailable")
	}
	t.Setenv(browser.PrivateNetworkEnv, "true")
	h := newAppTaskTestHandler(t)
	defer h.CloseBrowser()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Stream", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<button onclick="this.innerText='Changed'">Ready</button><style>body{animation:pulse 1s infinite}@keyframes pulse{to{background:red}}</style>`))
	}))
	defer site.Close()
	routes := h.Routes()
	stopped := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes.ServeHTTP(w, r)
		if r.Header.Get("Origin") == "" {
			stopped <- struct{}{}
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := h.browserService()
	state, err := s.Open(ctx, room.ID, site.URL)
	if err != nil {
		t.Fatal(err)
	}
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/rooms/" + room.ID + "/browsers/" + state.ID + "?stream=1"
	if conn, resp, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {"https://other.example"}}); err == nil {
		conn.Close()
		t.Fatal("accepted foreign origin")
	} else if resp == nil || resp.StatusCode != 403 {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(6 * time.Second))
		read := func() uint64 {
			t.Helper()
			for {
				kind, data, err := conn.ReadMessage()
				if err != nil {
					t.Fatal(err)
				}
				if len(data) == 8 {
					continue
				}
				if kind != websocket.BinaryMessage || len(data) < 10 || data[8] != 0xff || data[9] != 0xd8 {
					t.Fatal("expected JPEG frame")
				}
				return binary.BigEndian.Uint64(data)
			}
		}
		first := read()
		control, err := s.TakeControl(ctx, room.ID, state.ID)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := s.UserScreenshot(ctx, room.ID, state.ID, false, control.Token)
		if err != nil || frame.Revision <= first {
			t.Fatalf("takeover: %v", err)
		}
		for read() != frame.Revision {
		}
		if _, err = s.RunUser(ctx, room.ID, state.ID, browser.Command{Action: "pointer", X: 18, Y: 15, FrameRevision: frame.Revision}, control.Token); err != nil {
			t.Fatal(err)
		}
		if _, err = s.ReleaseControl(ctx, room.ID, state.ID, control.Token); err != nil {
			t.Fatal(err)
		}
		snap, err := s.Snapshot(ctx, room.ID, state.ID)
		if err != nil || !strings.Contains(snap.Content, "Changed") {
			t.Fatalf("agent snapshot: %v %s", err, snap.Content)
		}
		_ = conn.Close()
		// Wait for the disconnected stream to finish its CDP stop call.
		select {
		case <-stopped:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
