package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelpreset"
	"github.com/gorilla/websocket"
)

func TestFullModelDiagnosticCapturesBothSidesOfProtocolConversion(t *testing.T) {
	upstreamBodies := []string{}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		upstreamBodies = append(upstreamBodies, string(raw))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "provider-request")
		io.WriteString(w, `{"id":"chat-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"full response"},"finish_reason":"stop"}]}`)
	}))
	defer model.Close()
	store := diagnostics.New(t.TempDir())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := store.Flush(ctx); err != nil {
			t.Errorf("flush diagnostic writes before removing temporary files: %v", err)
		}
	})
	record := store.Begin("r", "s", "", "agent", "turn")
	record.Running()
	// Explicit profile avoids unrelated provider discovery while using the real
	// Responses -> Chat Completions translator and the real HTTP client.
	profile := agent.AgentProfile{Provider: "api", APIProtocol: modelpreset.ChatCompletions, ModelID: "fixture-model", BaseURL: model.URL, APIKey: "opaque-provider-credential"}
	ctx := WithTaskProfile(diagnostics.WithRecord(context.Background(), record), profile)
	input := `{"model":"fixture-model","input":[{"role":"user","content":"` + strings.Repeat("complete history ", 1000) + `"}],"stream":false}`
	svc := NewService(config.ModelConfig{}, nil)
	response, err := svc.Responses(ctx, "agent", []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), "full response") {
		t.Fatalf("translation lost response: %s", output)
	}
	entries := []diagnostics.ContextEntry{}
	if err := store.ReadContext(context.Background(), record.Snapshot().ID, func(entry diagnostics.ContextEntry) error { entries = append(entries, entry); return nil }); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	var upstreamRequest map[string]any
	for _, entry := range entries {
		kinds[entry.Kind] = true
		if entry.Kind == "model.upstream_request" {
			_ = json.Unmarshal(entry.Data, &upstreamRequest)
		}
	}
	for _, kind := range []string{"model.runtime_request", "model.upstream_request", "model.upstream_response", "model.runtime_response"} {
		if !kinds[kind] {
			t.Fatalf("missing %s", kind)
		}
	}
	expected := map[string]any{}
	if len(upstreamBodies) != 1 {
		t.Fatalf("calls=%d", len(upstreamBodies))
	}
	_ = json.Unmarshal([]byte(upstreamBodies[0]), &expected)
	observed, _ := json.Marshal(upstreamRequest["body"])
	wanted, _ := json.Marshal(expected)
	if string(observed) != string(wanted) {
		t.Fatal("captured upstream request differs from wire")
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "opaque-provider-credential") {
		t.Fatal("provider credential leaked")
	}

}

func TestWebsocketDiagnosticsUsesPerMessageIdentityAcrossTurns(t *testing.T) {
	store := diagnostics.New("")
	a := store.Begin("r", "a", "", "agent", "a")
	b := store.Begin("r", "b", "", "agent", "b")
	a.Running()
	b.Running()
	a.RuntimeRef("session", "native-a", "")
	b.RuntimeRef("session", "native-b", "")
	ctx := diagnostics.WithNativeLookup(context.Background(), store, "agent", "", "")
	observer := newWebsocketDiagnostics(ctx, agent.AgentProfile{ModelID: "model", APIKey: "private-key"})
	for _, test := range []struct{ native, id, content string }{{"native-a", "response-a", "context-a"}, {"native-b", "response-b", "context-b"}} {
		metadata, _ := json.Marshal(map[string]string{"thread_id": "session", "turn_id": test.native})
		request, _ := json.Marshal(map[string]any{"type": "response.create", "input": test.content, "client_metadata": map[string]string{"x-codex-turn-metadata": string(metadata)}})
		observer.request(websocket.TextMessage, request, request, imageHistoryStats{})
		observer.response(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"`+test.id+`"}}`))
		observer.response(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","response_id":"`+test.id+`","delta":"`+test.content+`"}`))
		observer.response(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"`+test.id+`"}}`))
	}
	for _, test := range []struct {
		record          *diagnostics.Record
		want, forbidden string
	}{{a, "context-a", "context-b"}, {b, "context-b", "context-a"}} {
		var content strings.Builder
		if err := store.ReadContext(context.Background(), test.record.Snapshot().ID, func(entry diagnostics.ContextEntry) error { content.Write(entry.Data); return nil }); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(content.String(), test.want) || strings.Contains(content.String(), test.forbidden) {
			t.Fatalf("websocket identity mixed: %s", content.String())
		}
	}
}

func TestToolImageHistoryDiagnostics(t *testing.T) {
	const url = "data:image/png;base64,AAAA"
	input := append(viewImagePair("old", url), viewImagePair("latest", url)...)
	body, err := json.Marshal(map[string]any{"input": input})
	if err != nil {
		t.Fatal(err)
	}
	store := diagnostics.New("")
	record := store.Begin("room", "source", "", "agent", "turn")
	ctx := WithTaskProfile(diagnostics.WithRecord(t.Context(), record), openCSGTestProfile("https://example.invalid"))
	svc := NewService(config.ModelConfig{}, nil)
	var wireBytes int64
	svc.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		wireBytes = req.ContentLength
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	resp, err := svc.Responses(ctx, "agent", body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	fields := readImageHistoryFields(t, store, record)
	want := imageHistoryStats{Before: 2, After: 1, BytesBefore: 2 * len(url), BytesAfter: len(url), Duplicates: 1}
	if fields.History != want || fields.Before != len(body) || fields.After != wireBytes || wireBytes <= 0 {
		t.Fatalf("unexpected diagnostics %+v", fields)
	}
}

type imageHistoryFields struct {
	History imageHistoryStats `json:"tool_image_history"`
	Before  int               `json:"runtime_request_bytes"`
	After   int64             `json:"upstream_request_bytes"`
}

func readImageHistoryFields(t *testing.T, store *diagnostics.Store, record *diagnostics.Record) imageHistoryFields {
	t.Helper()
	var fields imageHistoryFields
	err := store.ReadContext(t.Context(), record.Snapshot().ID, func(entry diagnostics.ContextEntry) error {
		if entry.Kind == "model.upstream_request" {
			return json.Unmarshal(entry.Data, &fields)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestWebsocketImageHistoryDiagnostics(t *testing.T) {
	store := diagnostics.New("")
	record := store.Begin("r", "source", "", "agent", "turn")
	record.Running()
	record.RuntimeRef("session", "native", "")
	ctx := diagnostics.WithNativeLookup(t.Context(), store, "agent", "", "")
	profile := agent.AgentProfile{ModelID: "model"}
	const url = "data:image/png;base64,AAAA"
	input := append(viewImagePair("old", url), viewImagePair("new", url)...)
	original, err := json.Marshal(map[string]any{"type": "response.create", "input": input, "turn_metadata": map[string]string{"thread_id": "session", "turn_id": "native"}})
	if err != nil {
		t.Fatal(err)
	}
	rewritten, stats := rewriteResponsesWebsocketClientPayload(original, profile)
	observer := newWebsocketDiagnostics(ctx, profile)
	observer.request(websocket.TextMessage, original, rewritten, stats)
	fields := readImageHistoryFields(t, store, record)
	if stats.Duplicates != 1 || fields.History != stats || fields.Before != len(original) || fields.After != int64(len(rewritten)) || len(original) == len(rewritten) {
		t.Fatalf("unexpected WebSocket diagnostics %+v", fields)
	}
}
