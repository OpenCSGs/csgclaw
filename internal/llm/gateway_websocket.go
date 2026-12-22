package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/gorilla/websocket"
)

// Each response.create consumes a request slot. The socket itself may stay
// idle between turns without holding capacity. Never replay a websocket frame.
type gatewaySocket struct {
	scheduler *gatewayScheduler
	request   *http.Request
	mu        sync.Mutex
	pending   []func()
	active    map[string]func()
}

func (g *gatewaySocket) frame(kind int, payload []byte, outgoing bool) error {
	if g == nil || kind != websocket.TextMessage {
		return nil
	}
	var frame gatewayFrame
	if json.Unmarshal(payload, &frame) != nil {
		return nil
	}
	if outgoing {
		if frame.Type != "response.create" && frame.Type != "" {
			return nil
		}
		release, err := g.scheduler.acquire(g.request, gatewayRetryBudget)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(g.request.Context(), release)
		g.mu.Lock()
		g.pending = append(g.pending, func() { stop(); release() })
		g.mu.Unlock()
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	id := frame.ID
	if id == "" {
		id = frame.Response.ID
	}
	switch frame.Type {
	case "response.created":
		if id != "" && len(g.pending) > 0 && g.active[id] == nil {
			g.active[id], g.pending = g.pending[0], g.pending[1:]
		}
	case "response.completed", "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
		g.scheduler.observeFrame(g.request, frame)
		if release := g.active[id]; release != nil {
			delete(g.active, id)
			release()
		} else if len(g.pending) > 0 {
			g.pending[0]()
			g.pending = g.pending[1:]
		} else if id == "" && len(g.active) == 1 {
			for key, release := range g.active {
				delete(g.active, key)
				release()
			}
		}
	}
	return nil
}
