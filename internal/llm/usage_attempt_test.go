package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelprovider"
	"csgclaw/internal/modelusage"
)

func TestUsageAttemptInterruptedAndRetried(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	ctx := WithNativeRequestMetadata(t.Context(), "private-session", "private-turn")
	ctx = context.WithValue(ctx, modelRequestContextKey{}, modelRequestContext{agent: "agent-a", runtimeModel: "stale"})
	ids := []string{"synthetic-request", "synthetic-replay"}
	var legacy []*modelusage.Usage
	ctx = modelusage.WithRequestObserver(ctx, func(u *modelusage.Usage) { legacy = append(legacy, u) })
	first := `data: {"type":"message_start","message":{"model":"auto","usage":{"input_tokens":200,"cache_read_input_tokens":800}}}

data: {"type":"message_delta","usage":{"output_tokens":2}}

data: {"type":"message_delta","usage":{"output_tokens":5}}

`
	end := `data: {"type":"response.completed","response":{"model":"auto","routed_model":"fixture-v2","usage":{"input_tokens":1000,"output_tokens":0,"input_tokens_details":{"cached_tokens":800}},"output":"private-result"}}

`
	for i, wire := range []string{first, end + end + "data: [DONE]\n\n"} {
		requestCtx := context.WithValue(ctx, modelExchangeKey{}, &modelExchange{usageLogger: logger, id: ids[i]})
		req, err := http.NewRequestWithContext(requestCtx, "POST", "https://fixture.invalid/responses", strings.NewReader(`{"model":"auto","input":"private-body"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer private-key")
		req.Header.Set(routerTurnHeader, "turn_11111111111111111111111111111111")
		req.Header.Set(modelprovider.OpenCSGAutoProfileHeader, "quality")
		client := &http.Client{Transport: sessionModelRoundTripper(func(*http.Request) (*http.Response, error) {
			var reader io.Reader = iotest.OneByteReader(strings.NewReader(wire))
			if i == 0 {
				reader = io.MultiReader(reader, iotest.ErrReader(io.ErrUnexpectedEOF))
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(reader)}, nil
		})}
		// Caller-driven replay only. The transport must never replay a delivered stream.
		resp, err := new(Service).modelRequestWithRecovery(client, req, true)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(got) != wire || i == 0 && err != io.ErrUnexpectedEOF || i == 1 && err != nil {
			t.Fatalf("wire changed or wrong error: %v", err)
		}
	}
	if len(legacy) != 2 || legacy[0] != nil || legacy[1] == nil || legacy[1].Input != 1000 || legacy[1].Cached != 800 {
		t.Fatalf("legacy: %+v", legacy)
	}
	var rows []usageRecord
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var entry struct {
			Msg         string
			Observation usageRecord
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Msg != "model.usage" {
			continue
		}
		if bytes.Contains(line, []byte("private-")) || bytes.Contains(line, []byte("turn_111")) {
			t.Fatal("unsafe usage log")
		}
		rows = append(rows, entry.Observation)
	}
	if len(rows) != 2 {
		t.Fatalf("records: %v", rows)
	}
	for i, r := range rows {
		if r.TurnID == "" || r.TurnID != rows[0].TurnID || r.RequestID != ids[i] || r.Attempt != 1 || r.RetryCount != 0 || r.Role != "worker" || r.Requested != "auto" || r.Tier != "quality" || r.Reported != "auto" || r.InputTotal == nil || *r.InputTotal != 1000 || r.CacheRatio == nil || *r.CacheRatio != 0.8 {
			t.Fatal(r)
		}
	}
	a, b := rows[0], rows[1]
	if a.Status != "interrupted" || a.Routed != "unknown" || a.RoutedSource != "" || a.ReportedSource != "message.model" {
		t.Fatal(a)
	}
	if b.Status != "completed" || b.Routed != "fixture-v2" || b.RoutedSource != "response.routed_model" || b.ReportedSource != "response.model" {
		t.Fatal(b)
	}
	checkCounter(t, a.Usage.Input, 200, "message.usage.input_tokens")
	checkCounter(t, a.Usage.Output, 5, "usage.output_tokens")
	checkCounter(t, a.Usage.Cached, 800, "message.usage.cache_read_input_tokens")
	checkCounter(t, b.Usage.Input, 1000, "response.usage.input_tokens")
	checkCounter(t, b.Usage.Output, 0, "response.usage.output_tokens")
	checkCounter(t, b.Usage.Cached, 800, "response.usage.input_tokens_details.cached_tokens")
}

func checkCounter(t *testing.T, c *modelusage.Counter, n int64, path string) {
	t.Helper()
	if c == nil || c.Value != n || c.Source != path {
		t.Fatalf("counter=%+v want %d from %s", c, n, path)
	}
}

func TestUsageAttemptJSON(t *testing.T) {
	for _, model := range []string{"auto", "physical-echo", "private-key", "turn_11111111111111111111111111111111"} {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://fixture.invalid", nil)
		req.Header.Set("Authorization", "Bearer private-key")
		a := newUsageAttempt(req, &modelExchange{id: "fixture"}, 1, 0)
		wire := `{"model":"` + model + `","routed_model":"auto","usage":{"prompt_tokens":1000,"total_tokens":1010},"tool_result":"private-body"}`
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))}
		observeAttemptUsage(resp, false, nil, a)
		_, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || a.Status != "completed" || a.Routed != "unknown" || a.RoutedSource != "" || a.ReportedSource != "model" || a.Usage.Output != nil || a.Usage.Cached != nil || a.CacheRatio != nil {
			t.Fatal(a.usageRecord)
		}
		checkCounter(t, a.Usage.Input, 1000, "usage.prompt_tokens")
		if model == "auto" || model == "physical-echo" {
			if a.Reported != model {
				t.Fatal(a.usageRecord)
			}
		} else if a.Reported != "unknown" {
			t.Fatal("unsafe model")
		}
		if strings.Contains(a.usageRecord.String(), "private-") {
			t.Fatal("unsafe text log")
		}
	}
}

func TestUsageAttemptRecoveryLoop(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, &modelExchange{usageLogger: logger, id: "synthetic-retry"})
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://fixture.invalid/responses", strings.NewReader(`{"model":"auto"}`))
	calls := 0
	client := &http.Client{Transport: sessionModelRoundTripper(func(*http.Request) (*http.Response, error) {
		calls++
		status, body := 200, `{"model":"auto","usage":{"output_tokens":0}}`
		if calls == 1 {
			status, body = 502, `{"error":{"message":"tls handshake EOF"},"usage":{"input_tokens":7}}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	resp, err := new(Service).modelRequestWithRecovery(client, req, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if calls != 2 || err != nil {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	count := 0
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var entry struct {
			Msg         string
			Observation usageRecord
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Msg != "model.usage" {
			continue
		}
		r := entry.Observation
		if r.RetryCount != count || r.Attempt != uint64(count+1) {
			t.Fatal(r)
		}
		if count == 0 {
			if r.Status != "failed" || r.Usage.Output != nil {
				t.Fatal(r)
			}
			checkCounter(t, r.Usage.Input, 7, "usage.input_tokens")
		} else {
			if r.Status != "completed" || r.Usage.Input != nil {
				t.Fatal(r)
			}
			checkCounter(t, r.Usage.Output, 0, "usage.output_tokens")
		}
		count++
	}
	if count != 2 {
		t.Fatalf("observations=%d", count)
	}
}

func TestUsageAttemptFallback(t *testing.T) {
	x := new(modelExchange)
	for i, path := range []string{"/responses", "/responses", "/chat/completions", "/chat/completions"} {
		attempt, retries := x.nextAttempt(path)
		if attempt != uint64(i+1) || retries != []int{0, 1, 1, 2}[i] {
			t.Fatalf("attempt=%d retries=%d", attempt, retries)
		}
	}
}

func TestUsageAttemptLargeResponse(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, size := range []int{maxUsageEventBytes - 256, maxUsageEventBytes + 1} {
			prefix, suffix := "{", "}"
			if stream {
				prefix = "data: " + `{"type":"response.completed","response":{`
				suffix = "}}\n\n"
			}
			body := io.MultiReader(strings.NewReader(prefix+`"output":"`), strings.NewReader(strings.Repeat("x", size)), strings.NewReader(`","model":"auto","usage":{"input_tokens":4,"output_tokens":1}`+suffix))
			a := &usageAttempt{ctx: t.Context()}
			resp := &http.Response{StatusCode: 200, Body: io.NopCloser(body)}
			var legacy *modelusage.Usage
			observeAttemptUsage(resp, stream, func(u *modelusage.Usage) { legacy = u }, a)
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if size > maxUsageEventBytes {
				if legacy != nil || a.Status != "unmeasured" || a.Usage.Input != nil || a.Usage.Output != nil {
					t.Fatal(a.usageRecord)
				}
				continue
			}
			path := ""
			if stream {
				path = "response."
			}
			if legacy == nil || legacy.Input != 4 || a.Status != "completed" || a.Reported != "auto" || a.ReportedSource != path+"model" {
				t.Fatal(a.usageRecord)
			}
			checkCounter(t, a.Usage.Input, 4, path+"usage.input_tokens")
			checkCounter(t, a.Usage.Output, 1, path+"usage.output_tokens")
		}
	}
}

func TestUsageAttemptStreamEnds(t *testing.T) {
	for _, tc := range []struct {
		name, wire, status, source string
		early                      bool
	}{
		{"chat", `data: {"choices":[{"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":9}}

`, "completed", "usage.prompt_tokens", false},
		{"messages", `data: {"type":"message_start","message":{"usage":{"input_tokens":9}}}

data: {"type":"message_stop"}

data: {"type":"message_stop","usage":{"input_tokens":100}}

`, "completed", "message.usage.input_tokens", false},
		{"early close", "data: {\"usage\":{\"prompt_tokens\":9}}\n\n", "interrupted", "usage.prompt_tokens", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &usageAttempt{ctx: t.Context()}
			calls := 0
			resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.wire))}
			observeAttemptUsage(resp, true, func(u *modelusage.Usage) {
				calls++
				if u != nil {
					t.Error("partial legacy usage")
				}
			}, a)
			if _, err := io.CopyN(io.Discard, resp.Body, int64(len(tc.wire))); err != nil {
				t.Fatal(err)
			}
			if !tc.early {
				if _, err := io.Copy(io.Discard, resp.Body); err != nil {
					t.Fatal(err)
				}
			}
			resp.Body.Close()
			if calls != 1 || a.Status != tc.status || a.Usage.Output != nil || a.CacheRatio != nil {
				t.Fatal(calls, a.usageRecord)
			}
			checkCounter(t, a.Usage.Input, 9, tc.source)
		})
	}
}

func TestUsageAttemptConcurrentClose(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	calls := 0
	b := &usageObservedBody{ReadCloser: reader, stream: true, limit: maxUsageEventBytes, observer: func(*modelusage.Usage) { calls++ }}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = io.Copy(io.Discard, b) }()
	if _, err := io.WriteString(writer, "data: {}\n\n"); err != nil {
		t.Fatal(err)
	}
	b.Close()
	<-done
	if calls != 1 {
		t.Fatalf("settled %d times", calls)
	}
}

func TestUsageAttemptNonGatewayCapture(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	store := diagnostics.New("")
	record := store.Begin("room", "session", "", "agent", "turn")
	record.Running()
	ctx := diagnostics.WithRecord(t.Context(), record)
	exchange := &modelExchange{usageLogger: logger, id: "synthetic", recorder: diagnostics.NewRecorder(ctx)}
	ctx = context.WithValue(ctx, modelExchangeKey{}, exchange)
	req, err := newProfileJSONRequest(ctx, "https://private-user:private-pass@fixture.invalid/chat/completions?api-version=demo&key=private-key&key=private-other&Access%5FToken=private-token&client_secret=private-secret&Auth=private-auth&Signature=private-signature#private-fragment", []byte(`{"model":"true-model","messages":["private-body"]}`), "private-secret", map[string]string{"X-Token-Enabled": "true", routerTurnHeader: "private-id"})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: sessionModelRoundTripper(func(*http.Request) (*http.Response, error) {
		wire := `{"model":"auto:private-id","routed_model":"private-secret","tool_result":"private-result","usage":{"completion_tokens":0}}`
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(wire))}, nil
	})}
	resp, err := new(Service).modelRequestAttempt(client, req, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	count, requests := 0, 0
	err = store.ReadContext(ctx, record.Snapshot().ID, func(entry diagnostics.ContextEntry) error {
		if entry.Kind == "model.upstream_request" {
			requests++
			var request struct{ URL string }
			if json.Unmarshal(entry.Data, &request) != nil || !strings.HasPrefix(request.URL, "https://fixture.invalid/chat/completions?") || strings.Contains(request.URL, "private-") {
				t.Fatal("unexpected diagnostic URL")
			}
			captured, err := http.NewRequest("POST", request.URL, nil)
			if err != nil || captured.URL.Query().Get("api-version") != "demo" {
				t.Fatal("lost API version")
			}
			for _, key := range []string{"key", "Access_Token", "client_secret", "Auth", "Signature"} {
				if captured.URL.Query().Get(key) != "[redacted]" {
					t.Fatalf("unmasked query parameter %s", key)
				}
			}
		}
		if entry.Kind != "model.usage" {
			return nil
		}
		count++
		var row usageRecord
		if err := json.Unmarshal(entry.Data, &row); err != nil {
			return err
		}
		if bytes.Contains(entry.Data, []byte("private-")) || row.Requested != "true-model" || row.Reported != "unknown" || row.Routed != "unknown" {
			t.Fatal("unsafe or incorrect usage capture")
		}
		checkCounter(t, row.Usage.Output, 0, "usage.completion_tokens")
		return nil
	})
	if err != nil || count != 1 || requests != 1 || !strings.Contains(logs.String(), "true-model") || !strings.Contains(logs.String(), "model.usage") || strings.Contains(logs.String(), "private-") {
		t.Fatalf("usage capture count=%d err=%v or unsafe text log", count, err)
	}
}

func TestUsageAttemptDecoderClose(t *testing.T) {
	for _, complete := range []bool{true, false} {
		wire := `{"model":"auto","usage":{"prompt_tokens":1000,"completion_tokens":0}}`
		a := &usageAttempt{ctx: t.Context()}
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))}
		calls := 0
		observeAttemptUsage(resp, false, func(u *modelusage.Usage) {
			calls++
			if u != nil {
				t.Error("legacy callback requires EOF")
			}
		}, a)
		if complete {
			var data map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
				t.Fatal(err)
			}
		} else if _, err := io.CopyN(io.Discard, resp.Body, int64(len(wire)-1)); err != nil {
			t.Fatal(err)
		}
		if calls != 0 {
			t.Fatal("unexpected EOF")
		}
		resp.Body.Close()
		resp.Body.Close()
		if calls != 1 {
			t.Fatal(calls)
		}
		if complete {
			if a.Status != "completed" || a.Reported != "auto" || a.CacheRatio != nil {
				t.Fatal(a.usageRecord)
			}
			checkCounter(t, a.Usage.Input, 1000, "usage.prompt_tokens")
			checkCounter(t, a.Usage.Output, 0, "usage.completion_tokens")
		} else if a.Status != "interrupted" || a.Usage.Input != nil {
			t.Fatal(a.usageRecord)
		}
	}
}

func TestUsageAttemptLimits(t *testing.T) {
	for _, tc := range []struct {
		code, limit int
		status      string
	}{
		{200, 1 << 20, "unmeasured"}, {502, 16 << 10, "failed"},
	} {
		wire := `{"usage":{"input_tokens":1},"output":"` + strings.Repeat("a", tc.limit) + `"}`
		a := &usageAttempt{ctx: t.Context()}
		resp := &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(wire))}
		observeAttemptUsage(resp, false, nil, a)
		n, err := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err != nil || n != int64(len(wire)) || a.Status != tc.status || a.Usage.Input != nil {
			t.Fatal(n, err, a.usageRecord)
		}
	}
}

func TestUsageAttemptFinalCredentials(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, &modelExchange{usageLogger: logger, id: "fixture"})
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://fixture.invalid/responses?key=private%2Dquery", strings.NewReader(`{"model":"private-late"}`))
	client := &http.Client{Transport: sessionModelRoundTripper(func(r *http.Request) (*http.Response, error) {
		final := r.Clone(r.Context())
		final.Header.Set("Authorization", "Bearer private-late")
		return &http.Response{Request: final, StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"model":"private-query","routed_model":"private-late","tool_result":"private-tool"}`))}, nil
	})}
	resp, err := new(Service).modelRequestAttempt(client, req, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Contains(logs.String(), "private-") || !strings.Contains(logs.String(), "model.usage") {
		t.Fatal("missing or unsafe log")
	}
}

func TestUsageAttemptResumeAfterOversizedEvent(t *testing.T) {
	wire := "data: " + strings.Repeat("x", 256) + "\r\ndata: {\"usage\":{\"input_tokens\":99}}\r\n\r\n" +
		"data: {\"usage\":{\"output_tokens\":0}}\r\n\r\ndata: [DONE]\r\n\r\n"
	a := &usageAttempt{ctx: t.Context()}
	b := &usageObservedBody{ReadCloser: io.NopCloser(iotest.OneByteReader(strings.NewReader(wire))), stream: true, attempt: a, limit: 64}
	got, err := io.ReadAll(b)
	b.Close()
	if err != nil || string(got) != wire || a.Status != "completed" || a.Usage.Input != nil {
		t.Fatal(err, a.usageRecord)
	}
	checkCounter(t, a.Usage.Output, 0, "usage.output_tokens")
}

func TestUsageAttemptRouteAliases(t *testing.T) {
	for _, alias := range []string{"auto", "AUTO:quality", "auto-quality", "Auto/balanced", "auto_economy", "auto.quality", "quality", "Balanced", "economy", "UNKNOWN"} {
		var a usageAttempt
		a.observe(map[string]any{"routed_model": "fixture-v2"}, "")
		a.observe(map[string]any{"routed_model": alias}, "response.")
		if a.Routed != "unknown" || a.RoutedSource != "" {
			t.Fatalf("%s: %v", alias, a.usageRecord)
		}
	}
}

func TestUsageAttemptDisabled(t *testing.T) {
	exchange := &modelExchange{usageLogger: slog.New(slog.DiscardHandler)}
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, exchange)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://fixture.invalid/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	body := io.NopCloser(strings.NewReader("data: [DONE]\n\n"))
	client := &http.Client{Transport: sessionModelRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: body}, nil
	})}
	resp, err := new(Service).modelRequestAttempt(client, req, true)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Body != body || exchange.attempt.Load() != 1 {
		t.Fatal("disabled diagnostics should count attempts without wrapping the stream")
	}
}

func TestUsageAttemptGatewayWithoutRecorder(t *testing.T) {
	exchange := &modelExchange{openCSG: true, usageLogger: slog.New(slog.DiscardHandler)}
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, exchange)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://fixture.invalid/responses", strings.NewReader(`{"model":"auto"}`))
	if err != nil {
		t.Fatal(err)
	}
	getBody := req.GetBody
	reads := 0
	req.GetBody = func() (io.ReadCloser, error) {
		reads++
		return getBody()
	}
	client := &http.Client{Transport: sessionModelRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"model":"auto"}`))}, nil
	})}
	resp, err := new(Service).modelRequestAttempt(client, req, false)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// Without diagnostics only the existing request log summary needs a copy.
	if reads != 1 || exchange.attempt.Load() != 1 {
		t.Fatalf("gateway request capture reads=%d attempts=%d", reads, exchange.attempt.Load())
	}
}

func TestUsageFirstDelta(t *testing.T) {
	a := &usageAttempt{started: time.Now().Add(-time.Second)}
	b := usageObservedBody{attempt: a, stream: true, limit: maxUsageEventBytes}
	for _, data := range []string{`{"type":"response.created"}`, `{"choices":[{"delta":{"role":"assistant"}}]}`} {
		b.inspect([]byte("data: " + data + "\n\n"))
		if a.FirstDeltaMS != nil {
			t.Fatal("metadata counted as model output")
		}
	}
	for _, data := range []string{`{"type":"response.output_text.delta","delta":"hello"}`, `{"choices":[{"delta":{"tool_calls":[{}]}}]}`, `{"type":"content_block_delta","delta":{"thinking":"hello"}}`} {
		a.FirstDeltaMS = nil
		b.inspect([]byte("data: " + data + "\n\n"))
		first := a.FirstDeltaMS
		b.inspect([]byte("data: " + data + "\n\n"))
		if first == nil || *first < 1000 || a.FirstDeltaMS != first {
			t.Fatal("missing or overwritten first delta")
		}
	}
	a.finish("completed")
	if a.DurationMS < *a.FirstDeltaMS {
		t.Fatal("duration excludes streaming")
	}
}
