package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"github.com/gorilla/websocket"
)

func TestDesktopWebsocketNegotiation(t *testing.T) {
	for _, allow := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allow {
				http.NotFound(w, r)
				return
			}
			conn, err := responsesWebsocketUpgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			for i := 0; i < 2; i++ {
				var msg map[string]any
				if err := conn.ReadJSON(&msg); err != nil {
					t.Error(err)
					return
				}
				if msg["model"] != "fixture-model" || msg["filtered"] != true || i == 1 && msg["previous_response_id"] != "first" {
					t.Error("lost routing or continuation")
				}
				_ = conn.WriteJSON(map[string]any{"type": "response.completed"})
			}
		}))
		defer server.Close()
		s := appToolsResponseService(t, server.URL)
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			err := s.ResponsesWebsocket(w, r, agent.ManagerUserID, func(raw []byte) []byte { return bytes.Replace(raw, []byte("false"), []byte("true"), 1) })
			var e *HTTPError
			if errors.As(err, &e) {
				http.Error(w, e.Message, e.Status)
			} else if err != nil {
				t.Error(err)
			}
		}))
		defer proxy.Close()
		client, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(proxy.URL, "http"), nil)
		if !allow {
			if err == nil || resp == nil || resp.StatusCode != 426 {
				t.Fatalf("expected HTTP fallback, got %v %v", err, resp)
			}
			resp.Body.Close()
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		client.SetReadDeadline(time.Now().Add(5 * time.Second))
		for _, data := range []string{`{"type":"response.create","filtered":false,"input":[]}`, `{"type":"response.create","filtered":false,"previous_response_id":"first","input":[]}`} {
			if err := client.WriteMessage(websocket.TextMessage, []byte(data)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := client.ReadMessage(); err != nil {
				t.Fatal(err)
			}
		}
		client.Close()
	}
}

func TestDesktopHTTPPhases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"test\"}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	var logs bytes.Buffer
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, &modelExchange{usageLogger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/responses", strings.NewReader("{}"))
	resp, err := (&Service{}).modelRequestAttempt(srv.Client(), req, true)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	var entry struct{ Observation usageRecord }
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	r := entry.Observation
	if r.RequestBytes != 2 || r.ResponseHeaderMS == nil || r.UploadMS == nil || r.AfterUploadMS == nil || r.OutputMS == nil || r.FirstDeltaMS == nil || *r.ResponseHeaderMS > *r.FirstDeltaMS {
		t.Fatalf("incomplete timing %v", r)
	}
}
