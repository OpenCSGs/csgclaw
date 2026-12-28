package llm

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentmemory"
	"csgclaw/internal/config"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelprovider"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func TestContextLimitDiagnosticsRespectHTTPStatus(t *testing.T) {
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, &modelExchange{id: "fixture", openCSG: true})
	body := []byte(`{"error":{"code":400,"message":"This model's maximum context length is 8192 tokens. However, your request has 8193 input tokens."}}`)
	for _, tc := range []struct {
		status int
		code   string
	}{
		{http.StatusOK, modelprovider.ContextLengthExceeded},
		{http.StatusBadRequest, modelprovider.ContextLengthExceeded},
		{http.StatusUnprocessableEntity, modelprovider.ContextLengthExceeded},
		{http.StatusRequestEntityTooLarge, modelprovider.RequestTooLarge},
		{http.StatusTooManyRequests, ""},
		{http.StatusInternalServerError, ""},
	} {
		got := modelRequestFailure(ctx, &http.Response{StatusCode: tc.status}, body, nil)
		if got.Code != tc.code {
			t.Errorf("HTTP %d: got %q, want %q", tc.status, got.Code, tc.code)
		}
	}
}

func TestRateLimitFeedbackUsesEvidenceFromTheErrorCode(t *testing.T) {
	for _, test := range []struct {
		code, source string
		openCSG      bool
	}{
		{"capacity_exceeded", "gateway", true},
		{"queue_full", "gateway", true},
		{"user_rate_limit_exceeded", "gateway", true},
		{"user_g_rate_limit_exceeded", "gateway", true},
		{"token_plan_quota_exceeded", "gateway", true},
		{"upstream_rate_limit_exceeded", "upstream", true},
		{"Throttling.RateQuota", "upstream", true},
		{"Throttling.AllocationQuota", "upstream", true},
		{"Throttling.ResourceExhausted", "upstream", true},
		{"rate_limit_exceeded", "upstream", true},
		{"", "unknown", true},
		{"rate_limit_exceeded", "upstream", false},
	} {
		ctx := context.WithValue(t.Context(), modelExchangeKey{}, &modelExchange{id: "fixture", openCSG: test.openCSG})
		resp := &http.Response{StatusCode: http.StatusTooManyRequests}
		status := modelRequestFailure(ctx, resp, []byte(`{"error":{"type":"rate_limit_error","code":"`+test.code+`"}}`), nil)
		if status.Category != "rate_limit" || status.Source != test.source {
			t.Errorf("code %q, OpenCSG=%t: got %s/%s, want %s/rate_limit", test.code, test.openCSG,
				status.Source, status.Category, test.source)
		}
	}
}

func TestModelRetryAfterParsesGatewayMessageFallback(t *testing.T) {
	now := time.Now()
	if got := modelRetryAfter("", 0, "user RPM rate limit exceeded on gateway global scope: please retry after 37 seconds", now); got != 37*time.Second {
		t.Fatalf("got %v, want 37s", got)
	}
	if got := modelRetryAfter("5", 0, "please retry after 37 seconds", now); got != 37*time.Second {
		t.Fatalf("got %v, want 37s", got)
	}
	if got := modelRetryAfter("45", 0, "please retry after 37 seconds", now); got != 45*time.Second {
		t.Fatalf("got %v, want 45s", got)
	}
	if got := modelRetryAfter("", 0, "model capacity exceeded, please retry later", now); got != 0 {
		t.Fatalf("got %v, want 0", got)
	}
}

func TestGatewayRequestFeedback(t *testing.T) {
	const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, scenario := range []struct {
		name, category, source string
		attempts               int32
	}{
		{"rate-limit", "rate_limit", "gateway", 5},
		{"rate-limit-wait-limit", "rate_limit", "gateway", 1},
		{"connection", "connection", "client", 5},
		{"tls-handshake", "tls_timeout", "client", 5},
		{"timeout", "timeout", "client", 1},
		{"stream-idle", "timeout", "client", 1},
		{"truncated", "stream_interrupted", "gateway", 1},
		{"model-rejected", "rejected", "model", 1},
		{"upstream-error", "server", "upstream", 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			carrier := propagation.MapCarrier{"traceparent": traceparent, "tracestate": "qa=burst"}
			parentCtx := propagation.TraceContext{}.Extract(t.Context(), carrier)
			parent := trace.SpanContextFromContext(parentCtx)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				child := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header)))
				if !child.IsValid() || child.TraceID() != parent.TraceID() || child.SpanID() == parent.SpanID() || child.TraceState().String() != "qa=burst" || r.Header.Get("X-Request-ID") != "" {
					t.Errorf("invalid outgoing trace context: %+v", child)
				}
				w.Header().Set("X-Request-ID", "gateway-fixture")
				switch scenario.name {
				case "rate-limit":
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"error":{"code":"user_rate_limit_exceeded","message":"too many requests"}}`)
				case "rate-limit-wait-limit":
					w.Header().Set("Retry-After", "62")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"error":{"code":"user_rate_limit_exceeded","message":"too many requests"}}`)
				case "timeout":
					select {
					case <-r.Context().Done():
					case <-time.After(500 * time.Millisecond):
					}
				case "truncated":
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
				case "stream-idle":
					w.Header().Set("Content-Type", "text/event-stream")
					for range 20 {
						_, _ = io.WriteString(w, ": heartbeat\n\n")
						w.(http.Flusher).Flush()
						select {
						case <-r.Context().Done():
							return
						case <-time.After(15 * time.Millisecond):
						}
					}
				case "model-rejected":
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":{"code":"unsupported_feature","message":"fixture-key rejected","param":"tools"}}`)
				case "upstream-error":
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, `{"error":{"code":"upstream_response_invalid","message":"invalid response"}}`)
				}
			}))
			t.Cleanup(upstream.Close)
			svc := NewService(config.ModelConfig{}, nil)
			svc.modelHeaderTimeout = 100 * time.Millisecond
			svc.modelIdleTimeout = 100 * time.Millisecond
			if scenario.name == "connection" || scenario.name == "tls-handshake" {
				svc.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
					calls.Add(1)
					if scenario.name == "tls-handshake" {
						return nil, errors.New("net/http: TLS handshake timeout")
					}
					return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
				})
			}
			profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG, APIProtocol: "responses", BaseURL: upstream.URL + "/v1", APIKey: "fixture-key", ModelID: "qwen3.7-plus", ProfileComplete: true}
			record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
			record.Running()
			var statuses []diagnostics.ModelRequestStatus
			record.ObserveModelRequest(func(status diagnostics.ModelRequestStatus) { statuses = append(statuses, status) })
			ctx := WithTaskProfile(diagnostics.WithRecord(parentCtx, record), profile)
			resp, _ := svc.Responses(ctx, "agent", []byte(`{"input":"hello","stream":true}`))
			if resp != nil {
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			if calls.Load() != scenario.attempts || len(statuses) != int(scenario.attempts) {
				t.Fatalf("attempts=%d, published=%+v", calls.Load(), statuses)
			}
			for index, status := range statuses[:len(statuses)-1] {
				if status.State != "retrying" || status.Attempt != index+2 || status.MaxAttempts != 5 || status.RetryAt == nil || status.RequestID != statuses[len(statuses)-1].RequestID {
					t.Fatalf("retry status %+v", status)
				}
			}
			failure := statuses[len(statuses)-1]
			if failure.State != "failed" || failure.Category != scenario.category || failure.Source != scenario.source || failure.RequestID == "" || strings.Contains(failure.Details, "fixture-key") {
				t.Fatalf("unexpected failure %+v", failure)
			}
			if scenario.name == "rate-limit-wait-limit" {
				if failure.RetryAfterSeconds != 62 || failure.RetryWaitLimitSeconds != 60 {
					t.Fatalf("missing exact retry wait and limit: %+v", failure)
				}
			} else if failure.RetryAfterSeconds != 0 || failure.RetryWaitLimitSeconds != 0 {
				t.Fatalf("unexpected retry wait limit: %+v", failure)
			}
		})
	}
}

func TestGatewayWindowRecoveryAndBoundedWait(t *testing.T) {
	for _, seconds := range []int{31, 32, 33, 60, 61} {
		t.Run(strconv.Itoa(seconds), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				service := NewService(config.ModelConfig{}, nil)
				start := time.Now()
				calls := 0
				service.gatewayClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					code, body := http.StatusTooManyRequests, `{"error":{"code":"user_g_rate_limit_exceeded"}}`
					if calls == 2 {
						if time.Since(start) < time.Duration(seconds)*time.Second {
							t.Fatal("retried before reset")
						}
						code, body = 200, `{"id":"ok"}`
					}
					return &http.Response{StatusCode: code, Header: http.Header{"Retry-After": {strconv.Itoa(seconds)}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})
				ctx := service.withModelRequestContext(t.Context(), "agent", openCSGTestProfile("https://gateway.test"), nil)
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gateway.test/responses", strings.NewReader("{}"))
				if err != nil {
					t.Fatal(err)
				}
				resp, err := service.modelRequest(req, false)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if seconds > 60 {
					if calls != 1 || resp.StatusCode != 429 || time.Since(start) != 0 {
						t.Fatal("oversized wait was retried")
					}
				} else if calls != 2 || resp.StatusCode != 200 {
					t.Fatalf("wait %ds: attempts=%d status=%d", seconds, calls, resp.StatusCode)
				}
			})
		})
	}
}

func TestRepeatedResetDoesNotMisreportTheServerWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := NewService(config.ModelConfig{}, nil)
		start := time.Now()
		calls := 0
		service.gatewayClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"32"}},
				Body: io.NopCloser(strings.NewReader(`{"error":{"code":"user_g_rate_limit_exceeded"}}`)), Request: r}, nil
		})
		ctx := service.withModelRequestContext(t.Context(), "agent", openCSGTestProfile("https://gateway.test"), nil)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://gateway.test/responses", strings.NewReader("{}"))
		resp, err := service.modelRequest(req, false)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		final := ctx.Value(modelExchangeKey{}).(*modelExchange).failure.Load()
		if final == nil || final.RetryAfterSeconds != 32 || final.RetryBudgetSeconds != 90 || final.RetryWaitLimitSeconds != 0 || final.Attempt != 3 ||
			calls != 3 || time.Since(start) < 64*time.Second || time.Since(start) > gatewayRetryBudget {
			t.Fatalf("attempts=%d elapsed=%v failure=%+v", calls, time.Since(start), final)
		}
	})
}

func TestConcurrentAccountRetriesAreStaggered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var queue gatewayRetryQueue
		req, _ := http.NewRequest(http.MethodPost, "https://gateway.test/responses", nil)
		req.Header.Set("X-API-Key", "fixture-account-a")
		var last time.Duration
		for range 6 {
			delay, ok := queue.schedule(req, "user_g_rate_limit_exceeded", 0, time.Minute, gatewayRetryBudget)
			if !ok || delay < time.Minute || delay < last+250*time.Millisecond {
				t.Fatalf("unspaced retries: %v then %v", last, delay)
			}
			last = delay
		}
		if _, ok := queue.schedule(req, "user_g_rate_limit_exceeded", 0, time.Second, last); ok {
			t.Fatal("bypassed an existing reservation at the end of the budget")
		}
		req.Header.Set("X-API-Key", "fixture-account-b")
		if delay, ok := queue.schedule(req, "user_g_rate_limit_exceeded", 0, time.Second, time.Minute); !ok || delay > 2*time.Second {
			t.Fatal("shared a different account's retry queue")
		}
		req.Header.Set("X-API-Key", "fixture-account-a")
		req.Header.Set("Authorization", "Bearer fixture-account-c")
		if delay, ok := queue.schedule(req, "user_g_rate_limit_exceeded", 0, time.Second, time.Minute); !ok || delay > 2*time.Second {
			t.Fatal("shared different Authorization credentials' retry queue")
		}
		if _, ok := queue.schedule(req, "user_g_rate_limit_exceeded", 1, 31*time.Second, 30*time.Second); ok {
			t.Fatal("exceeded remaining wait budget")
		}
	})
}

func TestConcurrentRoomsShareRateLimitAndCancelIndependently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := NewService(config.ModelConfig{}, nil)
		var sharedCalls, sharedSuccesses, otherCalls atomic.Int32
		firstAttempts := make(chan struct{}, 3)
		releaseRateLimits := make(chan struct{})
		service.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Authorization") == "Bearer shared-account" {
				if sharedCalls.Add(1) <= 3 {
					firstAttempts <- struct{}{}
					<-releaseRateLimits
					return &http.Response{
						StatusCode: http.StatusTooManyRequests, Request: req,
						Header: http.Header{"Retry-After": {"2"}},
						Body:   io.NopCloser(strings.NewReader(`{"error":{"code":"user_g_rate_limit_exceeded"}}`)),
					}, nil
				}
			} else {
				otherCalls.Add(1)
			}
			if req.Header.Get("Authorization") == "Bearer shared-account" {
				sharedSuccesses.Add(1)
			}
			return &http.Response{
				StatusCode: http.StatusOK, Request: req,
				Header: http.Header{"Content-Type": {"text/event-stream"}},
				Body:   io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\"}\n\n")),
			}, nil
		})

		type turnResult struct {
			name string
			err  error
		}
		startTurn := func(ctx context.Context, room string, record *diagnostics.Record, key string, done chan<- turnResult) {
			go func() {
				profile := openCSGTestProfile("https://gateway.fixture.invalid")
				profile.APIKey = key
				ctx = WithTaskProfile(diagnostics.WithRecord(ctx, record), profile)
				response, err := service.Responses(ctx, room, []byte(`{"input":"continue","stream":true}`))
				if err == nil {
					_, err = io.ReadAll(response.Body)
					_ = response.Body.Close()
				}
				done <- turnResult{name: room, err: err}
			}()
		}

		done := make(chan turnResult, 4)
		records := make([]*diagnostics.Record, 3)
		updates := make([]chan diagnostics.ModelRequestStatus, 3)
		cancels := make([]context.CancelFunc, 3)
		for i, room := range []string{"room-a", "room-b", "room-c"} {
			ctx, cancel := context.WithCancel(t.Context())
			cancels[i] = cancel
			records[i] = diagnostics.New("").Begin(room, "source", "", room, room+"-turn")
			updates[i] = make(chan diagnostics.ModelRequestStatus, 4)
			records[i].ObserveModelRequest(func(status diagnostics.ModelRequestStatus) { updates[i] <- status })
			startTurn(ctx, room, records[i], "shared-account", done)
		}
		for range records {
			<-firstAttempts
		}
		close(releaseRateLimits)
		for _, update := range updates {
			for {
				if status := <-update; status.State == "retrying" {
					break
				}
			}
		}

		other := diagnostics.New("").Begin("room-other", "source", "", "other", "other-turn")
		startTurn(t.Context(), "room-other", other, "other-account", done)
		if result := <-done; result.name != "room-other" || result.err != nil || otherCalls.Load() != 1 {
			t.Fatalf("independent account was blocked: result=%+v calls=%d", result, otherCalls.Load())
		}

		cancels[2]()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		results := map[string]error{}
		for range 3 {
			result := <-done
			results[result.name] = result.err
		}
		if results["room-a"] != nil || results["room-b"] != nil || results["room-c"] == nil || !strings.Contains(results["room-c"].Error(), context.Canceled.Error()) {
			t.Fatalf("unexpected room outcomes: %+v", results)
		}
		if got := sharedCalls.Load(); got != 5 || sharedSuccesses.Load() != 2 {
			t.Fatalf("shared account sent %d requests and recovered %d turns, want 3 initial attempts and 2 successful resumes", got, sharedSuccesses.Load())
		}
	})
}

func TestGatewayStreamRecoveryWaitsForTerminalEvent(t *testing.T) {
	const delta = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
	for _, test := range []struct {
		name, terminal, want string
	}{
		{"completed", "data: {\"type\":\"response.completed\"}\n\n", "recovered"},
		{"failed", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"unsupported_feature\"}}}\n\n", "failed"},
		{"disconnected", "", "failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			finish := make(chan struct{})
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("X-Request-ID", "original-gateway-request")
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				}
				w.Header().Set("X-Request-ID", "retried-gateway-request")
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, delta)
				w.(http.Flusher).Flush()
				select {
				case <-finish:
					_, _ = io.WriteString(w, test.terminal)
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(gateway.Close)
			record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
			record.Running()
			updates := make(chan diagnostics.ModelRequestStatus, 4)
			record.ObserveModelRequest(func(status diagnostics.ModelRequestStatus) { updates <- status })
			ctx := WithTaskProfile(diagnostics.WithRecord(t.Context(), record), openCSGTestProfile(gateway.URL))
			response, err := NewService(config.ModelConfig{}, nil).Responses(ctx, "agent", []byte(`{"input":"test","stream":true}`))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			select {
			case retry := <-updates:
				if retry.State != "retrying" || retry.GatewayRequestID != "original-gateway-request" {
					t.Fatalf("unexpected retry feedback: %+v", retry)
				}
			default:
				t.Fatal("expected retry feedback")
			}
			if _, err := io.ReadFull(response.Body, make([]byte, len(delta))); err != nil {
				t.Fatal(err)
			}
			select {
			case update := <-updates:
				t.Fatalf("premature feedback before the terminal event: %+v", update)
			default:
			}
			close(finish)
			_, _ = io.Copy(io.Discard, response.Body)
			select {
			case update := <-updates:
				if update.State != test.want || update.GatewayRequestID != "retried-gateway-request" {
					t.Fatalf("unexpected terminal feedback: %+v", update)
				}
			default:
				t.Fatal("stream ended without terminal feedback")
			}
		})
	}
}

func TestGatewayLargeTerminalEventCompletes(t *testing.T) {
	// The event type follows the large output so recognizing it requires
	// inspecting more than a fixed prefix. The event has no SSE event name.
	terminal := "data: {\"response\":{\"status\":\"completed\",\"output_text\":\"" +
		strings.Repeat("x", 70<<10) + "\"},\"type\":\"response.completed\"}\n\n"
	for _, test := range []struct {
		name  string
		retry bool
	}{
		{"first attempt", false},
		{"after rate limit", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 && test.retry {
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Request-ID", "large-terminal-request")
				_, _ = io.WriteString(w, terminal)
			}))
			t.Cleanup(gateway.Close)
			record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
			record.Running()
			var feedback []diagnostics.ModelRequestStatus
			record.ObserveModelRequest(func(status diagnostics.ModelRequestStatus) { feedback = append(feedback, status) })
			ctx := WithTaskProfile(diagnostics.WithRecord(t.Context(), record), openCSGTestProfile(gateway.URL))
			response, err := NewService(config.ModelConfig{}, nil).Responses(ctx, "agent", []byte(`{"input":"test","stream":true}`))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || string(body) != terminal {
				t.Errorf("reading terminal event: got %d bytes, want %d; read error: %v", len(body), len(terminal), err)
			}
			spans := modelSpans(record)
			if len(spans) == 0 || spans[len(spans)-1].Status != "completed" {
				t.Errorf("terminal event did not complete the request: %+v", spans)
			}
			if test.retry {
				if calls.Load() != 2 || len(feedback) != 2 || feedback[0].State != "retrying" || feedback[1].State != "recovered" ||
					feedback[1].RequestID != feedback[0].RequestID || feedback[1].GatewayRequestID != "large-terminal-request" {
					t.Errorf("unexpected retry feedback after completion: %+v", feedback)
				}
			} else if calls.Load() != 1 || len(feedback) != 0 {
				t.Errorf("successful first attempt emitted failure or retry feedback: %+v", feedback)
			}
		})
	}
}

func TestGatewayErrorDetailsStayInDiagnostics(t *testing.T) {
	const private = "quoted private task text"
	const providerError = `{"code":"unsupported_feature","message":"rejected ` + private + `","param":"tools"}`
	for _, test := range []struct {
		name        string
		status      int
		contentType string
		body        string
	}{
		{"HTTP", http.StatusBadRequest, "application/json", `{"error":` + providerError + `}`},
		{"event stream", http.StatusOK, "text/event-stream", "data: " + `{"type":"response.failed","response":{"error":` + providerError + "}}\n\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", test.contentType)
				w.Header().Set("X-Request-ID", "gateway-fixture")
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer gateway.Close()
			store := diagnostics.New(t.TempDir())
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := store.Flush(ctx); err != nil {
					t.Error(err)
				}
			})
			record := store.Begin("room", "source", "", "agent", "turn")
			record.Running()
			var feedback []diagnostics.ModelRequestStatus
			record.ObserveModelRequest(func(status diagnostics.ModelRequestStatus) { feedback = append(feedback, status) })
			ctx := WithTaskProfile(diagnostics.WithRecord(t.Context(), record), openCSGTestProfile(gateway.URL))
			resp, err := NewService(config.ModelConfig{}, nil).Responses(ctx, "agent", []byte(`{"input":"test","stream":true}`))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || strings.Contains(string(body), private) {
				t.Fatalf("unexpected runtime response: %s, %v", body, err)
			}
			want := modelprovider.FriendlyUpstreamErrorMessage(http.StatusBadRequest, "unsupported_feature")
			if len(feedback) != 1 || feedback[0].Details != want || feedback[0].GatewayRequestID != "gateway-fixture" {
				t.Errorf("transcript feedback did not use the friendly error message: %+v", feedback)
			}
			captured := false
			err = store.ReadContext(t.Context(), record.Snapshot().ID, func(entry diagnostics.ContextEntry) error {
				if entry.Kind == "model.upstream_response" && strings.Contains(string(entry.Data), private) {
					captured = true
				}
				return nil
			})
			if err != nil || !captured {
				t.Fatalf("provider error was lost from diagnostics: %v", err)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

const tlsGatewayFailure = `{"error":{"code":"internal_server_error","message":"Post https://provider.invalid/responses: utls: TLS handshake: EOF"}}`

func TestChatAndMemoryShareStreamingConnectionRecovery(t *testing.T) {
	for _, operation := range []string{"responses", "chat", "memory"} {
		t.Run(operation, func(t *testing.T) {
			var calls atomic.Int32
			var original string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				count := calls.Add(1)
				if count == 1 {
					original = string(body)
				} else if original != string(body) {
					t.Error("retry changed the model request")
				}
				if !strings.Contains(string(body), `"stream":true`) || r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("shared route changed streaming or authentication")
				}
				if count == 1 {
					w.WriteHeader(500)
					_, _ = io.WriteString(w, tlsGatewayFailure)
					return
				}
				if count == 2 {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(429)
					_, _ = io.WriteString(w, `{"error":{"code":"model_cooldown","reset_seconds":0}}`)
					return
				}
				writeMemoryTestStream(w, "chat_completions", `{"changes":[{"entry_id":"","kind":"fact","text":"Stable fact","source_message_id":"m1"}]}`)
			}))
			t.Cleanup(upstream.Close)
			profile := agent.AgentProfile{Provider: agent.ProviderAPI, APIProtocol: "chat_completions", BaseURL: upstream.URL + "/v1", APIKey: "fixture-key", ModelID: "fixture-model", ProfileComplete: true}
			ctx := WithTaskProfile(t.Context(), profile)
			record := diagnostics.New("").Begin("room", "message", "", "agent", "turn")
			record.Running()
			record.RuntimeStart()
			ctx = diagnostics.WithRecord(ctx, record)
			svc := NewService(config.ModelConfig{}, nil)
			if operation == "memory" {
				changes, err := svc.ExtractAgentMemory(ctx, "agent", agentmemory.Extraction{Messages: []agentmemory.Message{{Source: agentmemory.Source{RoomID: "private", MessageID: "original-source"}, Text: "Remember this reusable fact"}}})
				if err != nil || len(changes) != 1 || changes[0].SourceMessageID != "original-source" {
					t.Fatalf("memory recovery failed: %+v, %v", changes, err)
				}
			} else {
				var response *UpstreamResponse
				var err error
				if operation == "responses" {
					response, err = svc.Responses(ctx, "agent", []byte(`{"input":"hello","stream":true}`))
				} else {
					response, err = svc.ChatCompletionsStream(ctx, "agent", []byte(`{"messages":[{"role":"user","content":"hello"}],"stream":true}`))
				}
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				_ = response.Body.Close()
				if err != nil || response.StatusCode != 200 || !strings.Contains(string(body), "Stable fact") {
					t.Fatalf("chat recovery failed: %d, %v", response.StatusCode, err)
				}
			}
			if calls.Load() != 3 {
				t.Fatalf("request attempts=%d", calls.Load())
			}
			if spans := modelSpans(record); len(spans) != 3 || spans[0].Status != "failed" || spans[1].Status != "failed" || spans[2].Status != "completed" {
				t.Fatalf("retry diagnostics lost attempts: %+v", spans)
			}
		})
	}
}

func TestModelConnectionRecoveryIsBoundedAndPreservesErrors(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		body     string
		attempts int
	}{
		{"tls", 500, tlsGatewayFailure, 5},
		{"auth", 401, `{"error":{"message":"expired authentication"}}`, 1},
		{"quota", 429, `{"error":{"code":"insufficient_quota"}}`, 1},
		{"ordinary server error", 500, `{"error":{"message":"generation failed"}}`, 1},
		{"large error", 502, strings.Repeat("large failure ", 4000), 1},
		{"long cooldown", 429, `{"error":{"code":"model_cooldown","last_upstream_error":"utls: TLS handshake: EOF","reset_seconds":999999999999999}}`, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			t.Cleanup(upstream.Close)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, upstream.URL, strings.NewReader(`{"input":"fixture"}`))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := NewService(config.ModelConfig{}, nil).modelRequest(req, true)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || string(body) != test.body || resp.StatusCode != test.status || calls.Load() != int32(test.attempts) {
				t.Fatalf("final error changed: status=%d calls=%d read=%v", resp.StatusCode, calls.Load(), err)
			}
		})
	}
}

func TestModelRecoveryCancellationAndNonReplayableBody(t *testing.T) {
	for _, replayable := range []bool{true, false} {
		t.Run(map[bool]string{true: "cancel wait", false: "non-replayable body"}[replayable], func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(500)
				_, _ = io.WriteString(w, tlsGatewayFailure)
			}))
			t.Cleanup(upstream.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			var body io.Reader = strings.NewReader("fixture")
			if !replayable {
				body = io.NopCloser(body)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL, body)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := NewService(config.ModelConfig{}, nil).modelRequest(req, true)
			if replayable {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("retry ignored cancellation: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
			}
			if calls.Load() != 1 {
				t.Fatalf("unsafe or canceled retry sent %d requests", calls.Load())
			}
		})
	}
}

func TestModelRecoveryNeverReplaysAPartiallyReadStream(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Length", "1000")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: partial output\n\n")
	}))
	t.Cleanup(upstream.Close)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, upstream.URL, strings.NewReader("fixture"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewService(config.ModelConfig{}, nil).modelRequest(req, true)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err == nil || !strings.Contains(string(body), "partial output") || calls.Load() != 1 {
		t.Fatalf("partial stream replayed or hidden: calls=%d error=%v", calls.Load(), err)
	}
}

func TestTruncatedModelErrorPreservesOversizeStatus(t *testing.T) {
	for _, status := range []int{http.StatusRequestEntityTooLarge, http.StatusBadRequest} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "512")
				w.WriteHeader(status)
				io.WriteString(w, "partial provider detail")
			}))
			defer server.Close()
			profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "model-test", BaseURL: server.URL, APIKey: "fixture"}
			svc := NewService(config.ModelConfig{}, protocolProfile{profile})
			resp, err := svc.Responses(t.Context(), "agent", []byte(`{"input":"hello"}`))
			if resp != nil {
				defer resp.Body.Close()
			}
			if status != http.StatusRequestEntityTooLarge {
				if err == nil {
					t.Fatal("unexpected success for truncated bad request")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != status || resp.Header.Get("Content-Length") != "" || !strings.Contains(string(body), modelprovider.RequestTooLarge) || strings.Contains(string(body), "partial provider detail") {
				t.Errorf("expected sanitized 413, got status %d, read error %v", resp.StatusCode, err)
			}
		})
	}
}

func TestModelStreamIdleTimeout(t *testing.T) {
	for raw, want := range map[string]time.Duration{"": time.Minute, "invalid": time.Minute, "0s": time.Minute, "-1s": time.Minute, " 45s ": 45 * time.Second} {
		t.Setenv("CSGCLAW_MODEL_IDLE_TIMEOUT", raw)
		svc := NewService(config.ModelConfig{}, nil)
		if svc.modelIdleTimeout != want || svc.modelHeaderTimeout != 90*time.Second {
			t.Fatalf("%q: idle=%s header=%s", raw, svc.modelIdleTimeout, svc.modelHeaderTimeout)
		}
	}
}

func TestNativeStreamRecoveryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
		ctx := WithNativeRequestMetadata(diagnostics.WithRecord(t.Context(), record), "thread", "turn")
		profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG, APIProtocol: "responses", BaseURL: "https://example.invalid/v1", ModelID: "model", ProfileComplete: true}
		ctx = WithTaskProfile(ctx, profile)
		diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{State: "failed", Category: "stream_interrupted", RequestID: "one"})
		record.StreamRetry(1, 5)
		time.Sleep(streamRecoveryBudget)
		svc := NewService(config.ModelConfig{}, nil)
		_, err := svc.Responses(ctx, "agent", []byte(`{"stream":true,"input":"hello"}`))
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) || httpErr.Code != "stream_retry_budget" || httpErr.Status != 400 {
			t.Fatalf("budget error: %v", err)
		}
	})
}

func TestNativeGatewayPermanentFailuresDoNotReconnect(t *testing.T) {
	for _, code := range []int{401, 402, 403, 408, 422, 500, 502, 503, 504} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				io.WriteString(w, `{"error":{"message":"denied"}}`)
			}))
			defer gateway.Close()
			record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
			var status diagnostics.ModelRequestStatus
			record.ObserveModelRequest(func(s diagnostics.ModelRequestStatus) { status = s })
			ctx := WithNativeRequestMetadata(diagnostics.WithRecord(t.Context(), record), "thread", "turn")
			ctx = WithTaskProfile(ctx, openCSGTestProfile(gateway.URL))
			response, err := NewService(config.ModelConfig{}, nil).Responses(ctx, "agent", []byte(`{"input":"hello","stream":true}`))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != 400 || status.HTTPStatus != code {
				t.Fatalf("runtime=%d diagnostics=%+v", response.StatusCode, status)
			}
		})
	}
}

func TestNativeGatewayTransportErrorStopsCodex(t *testing.T) {
	svc := NewService(config.ModelConfig{}, nil)
	svc.gatewayClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
	var status diagnostics.ModelRequestStatus
	record.ObserveModelRequest(func(s diagnostics.ModelRequestStatus) { status = s })
	ctx := WithNativeRequestMetadata(diagnostics.WithRecord(t.Context(), record), "thread", "turn")
	ctx = WithTaskProfile(ctx, openCSGTestProfile("https://gateway.test"))
	_, err := svc.Responses(ctx, "agent", []byte(`{"input":"test","stream":true}`))
	var terminal *HTTPError
	if !errors.As(err, &terminal) || terminal.Status != 400 || status.Category != "timeout" || status.Source != "client" || status.Attempt != 1 {
		t.Fatalf("err=%+v status=%+v", err, status)
	}
}

func TestNativeReconnectRateLimitBudget(t *testing.T) {
	for _, remaining := range []time.Duration{time.Second, 10 * time.Second} {
		t.Run(remaining.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				svc := NewService(config.ModelConfig{}, nil)
				calls := 0
				svc.gatewayClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					code, body := 429, `{"error":{"code":"capacity_exceeded"}}`
					if calls == 2 {
						code, body = 200, "data: {\"type\":\"response.completed\"}\n\n"
					}
					return &http.Response{StatusCode: code, Header: http.Header{"Retry-After": {"2"}, "Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})
				record := diagnostics.New("").Begin("room", "source", "", "agent", "turn")
				ctx := WithNativeRequestMetadata(diagnostics.WithRecord(t.Context(), record), "thread", "turn")
				ctx = WithTaskProfile(ctx, openCSGTestProfile("https://gateway.test"))
				diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{State: "failed", Category: "stream_interrupted", RequestID: "one"})
				record.StreamRetry(1, 5)
				time.Sleep(streamRecoveryBudget - remaining)
				start := time.Now()
				resp, err := svc.Responses(ctx, "agent", []byte(`{"input":"test","stream":true}`))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if remaining == time.Second {
					if calls != 1 || resp.StatusCode != 429 || time.Since(start) != 0 {
						t.Fatalf("retry exceeded budget: calls=%d status=%d", calls, resp.StatusCode)
					}
				} else if calls != 2 || resp.StatusCode != 200 || time.Since(start) < 2*time.Second {
					t.Fatalf("retry lost: calls=%d status=%d", calls, resp.StatusCode)
				}
			})
		})
	}
}
