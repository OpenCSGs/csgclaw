package diagnostics

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestToolDetailsWhitelistsAndRedactsInputs(t *testing.T) {
	details := ToolDetails("Run command", "", map[string]any{"rawInput": map[string]any{"cmd": "cat demo.txt", "workdir": "/workspace", "api_key": "private-key", "nested": map[string]any{"password": "private-password"}}, "output": "private-output"})
	data, _ := json.Marshal(details)
	text := string(data)
	for _, secret := range []string{"private-key", "private-password", "private-output"} {
		if strings.Contains(text, secret) {
			t.Fatalf("retained secret: %s", text)
		}
	}
	if details.Command != "cat demo.txt" || details.Directory != "/workspace" || !strings.Contains(details.Arguments, "[redacted]") {
		t.Fatalf("details=%+v", details)
	}
}

func TestToolDetailsPreservesNumericArgumentTokens(t *testing.T) {
	arguments := `{"decimal":1.000000000000000000001,"record_id":9007199254740993}`
	details := ToolDetails("Lookup", "", map[string]any{"arguments": arguments})
	if details.Arguments != arguments {
		t.Fatalf("tool argument summary changed numeric evidence: got %s, want %s", details.Arguments, arguments)
	}
}

func TestEventFloodReservesSpaceForModelAndToolTiming(t *testing.T) {
	store := New("")
	r := store.Begin("r", "s", "", "a", "t")
	r.Running()
	for i := 0; i < maxSpans*2; i++ {
		id := r.Start("event.deliver", "csgclaw", "")
		r.Annotate(id, SpanDetails{EventType: "text_delta"})
		r.End(id, "completed")
	}
	if id := r.Start("llm.request", "llm", ""); id == "" {
		t.Fatal("progress flood hid model requests")
	}
	if id := r.Start("tool.exec", "tool", "tool:1"); id == "" {
		t.Fatal("progress flood hid tools")
	}
	if !r.Snapshot().Incomplete {
		t.Fatal("truncation not visible")
	}
}

func TestNativeLookupRejectsCompletedTurn(t *testing.T) {
	store := New("")
	record := store.Begin("r", "s", "", "a", "t")
	record.Running()
	record.RuntimeRef("session", "native", "")
	if store.Native("a", "session", "native") != record {
		t.Fatal("active native identity not found")
	}
	record.Finish("canceled")
	if store.Native("a", "session", "native") != nil {
		t.Fatal("stale HTTP request attached to a completed turn")
	}
}

func TestRequestModelSurvivesLateNativeBinding(t *testing.T) {
	store := New("")
	record := store.Begin("room", "source", "", "agent", "turn")
	record.Running()
	record.RuntimeInfo("codex", "old-model")
	spans := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
	ctx, span := tracer.Start(t.Context(), "model bridge")
	ctx = WithNativeLookup(WithRequestModel(ctx, "glm-5.3-flash"), store, "agent", "session", "native-turn")
	update, finish := ObserveRequest(ctx, "responses")
	update(400, nil)
	record.RuntimeRef("session", "native-turn", "")
	finish("failed")
	span.End()
	if got := spans.Ended()[0].Attributes(); len(got) != 1 || got[0].Key != "csgclaw.turn_id" || got[0].Value.AsString() != "turn" {
		t.Fatalf("late request span has wrong turn attributes: %v", got)
	}
	snapshot := record.Snapshot()
	if snapshot.Runtime != "codex" || snapshot.Model != "glm-5.3-flash" {
		t.Fatalf("wrong execution identity: %+v", snapshot)
	}
	if len(snapshot.Spans) == 0 || snapshot.Spans[len(snapshot.Spans)-1].Details.HTTPStatus != 400 {
		t.Fatalf("lost delayed request observation: %+v", snapshot.Spans)
	}
}

func TestUnboundRequestsWithSameStartTimeGetSeparateSpans(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := New("")
		r := store.Begin("room", "source", "", "agent", "turn")
		r.Running()
		ctx := WithNativeLookup(t.Context(), store, "agent", "session", "native")
		updateOne, finishOne := ObserveRequest(ctx, "request1")
		updateTwo, finishTwo := ObserveRequest(ctx, "request2")
		updateOne(429, nil)
		updateTwo(200, nil)
		r.RuntimeRef("session", "native", "")
		finishOne("failed")
		finishTwo("completed")
		requests := map[string]int{}
		for _, span := range r.Snapshot().Spans {
			if span.Name == "llm.request" {
				requests[span.ID] = span.Details.HTTPStatus
			}
		}
		if len(requests) != 2 {
			t.Fatalf("expected two independent spans: %v", requests)
		}
	})
}
