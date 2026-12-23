package api

import (
	"context"
	"encoding/binary"
	"net/http"
	"time"

	"csgclaw/internal/browser"
	"github.com/gorilla/websocket"
)

func streamBrowser(w http.ResponseWriter, r *http.Request, s *browser.Service, room, id string) {
	// Keep Gorilla's same-origin check. No control tokens in URLs or frames.
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn.SetReadLimit(32)
	go func() {
		defer cancel()
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(20 * time.Second)) })
		// Process close/pong control messages. No application input is allowed.
		_, _, _ = conn.NextReader()
	}()
	_ = s.Screencast(ctx, room, id, func(frame browser.Frame) error {
		deadline := time.Now().Add(5 * time.Second)
		if frame.Data == nil {
			if err := conn.WriteControl(websocket.PingMessage, nil, deadline); err != nil {
				return err
			}
		}
		_ = conn.SetWriteDeadline(deadline)
		packet := make([]byte, 8+len(frame.Data))
		binary.BigEndian.PutUint64(packet, frame.Revision)
		copy(packet[8:], frame.Data)
		return conn.WriteMessage(websocket.BinaryMessage, packet)
	})
}
