package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"

	"github.com/gorilla/websocket"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/config"
)

func schedulerRequest(ctx context.Context, agent, model, key string) *http.Request {
	ctx = context.WithValue(ctx, modelRequestContextKey{}, modelRequestContext{agent: agent, model: model})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://fixture.invalid/v1/responses", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+key)
	return req
}

func TestGatewayFairnessPriorityAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s gatewayScheduler
		ctx := t.Context()
		acquire := func(c context.Context, agent string) (func(), error) {
			return s.acquire(schedulerRequest(c, agent, "model", "fixture"), gatewayRetryBudget)
		}
		var held []func()
		start := time.Now()
		for i := range gatewayParallel {
			release, err := acquire(ctx, "noisy")
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, release)
			if time.Since(start) != time.Duration(i)*gatewaySpacing {
				t.Fatal("unpaced admission")
			}
		}
		type result struct {
			name    string
			release func()
			err     error
		}
		done := make(chan result, 8)
		enqueue := func(c context.Context, id string) {
			go func() { r, e := acquire(c, id); done <- result{id, r, e} }()
			synctest.Wait()
		}
		enqueue(context.WithValue(ctx, titleRequestKey{}, true), "title")
		enqueue(ctx, "noisy")
		c, cancel := context.WithCancel(ctx)
		enqueue(c, "canceled")
		enqueue(ctx, "interactive")
		if len(done) != 0 {
			t.Fatal("exceeded concurrency limit")
		}
		cancel()
		if got := <-done; got.name != "canceled" || !errors.Is(got.err, context.Canceled) {
			t.Fatal("queue did not cancel")
		}
		time.Sleep(time.Second)
		held[0]()
		for _, want := range []string{"interactive", "noisy", "title"} {
			got := <-done
			if got.err != nil || got.name != want {
				t.Fatalf("admission=%s want %s: %v", got.name, want, got.err)
			}
			got.release()
		}
		for _, r := range held {
			r()
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(s.accounts) != 0 {
			t.Fatal("idle queue leaked")
		}
	})
}

func TestGatewayLimitsIncludeOpenBodiesAndSeparateAccounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewService(config.ModelConfig{}, nil)
		var calls atomic.Int32
		s.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{StatusCode: 200, Request: req, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"response.completed\"}\n\n"))}, nil
		})
		start := func(ctx context.Context, key string) *http.Response {
			ctx = s.withModelRequestContext(ctx, "user", openCSGTestProfile("https://fixture.invalid"), nil)
			resp, err := s.modelRequest(schedulerRequest(ctx, "user", "model", key), true)
			if err != nil {
				t.Error(err)
			}
			return resp
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := start(ctx, "a")
		var rest []*http.Response
		for range gatewayParallel - 1 {
			rest = append(rest, start(t.Context(), "a"))
		}
		done := make(chan *http.Response, 2)
		go func() { done <- start(t.Context(), "a") }()
		time.Sleep(time.Second)
		synctest.Wait()
		if calls.Load() != gatewayParallel {
			t.Fatal("released slot at headers")
		}
		other := start(t.Context(), "b")
		other.Body.Close()
		cancel()
		next := <-done
		first.Body.Close()
		go func() { done <- start(t.Context(), "a") }()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("double release on close after cancellation")
		}
		if _, err := io.ReadAll(next.Body); err != nil {
			t.Fatal(err)
		}
		last := <-done
		for _, resp := range append(rest, next, last) {
			resp.Body.Close()
		}
	})
}

func TestGatewayCooldownAlsoGatesFreshRequests(t *testing.T) {
	for _, global := range []bool{true, false} {
		name := "user_rate_limit_exceeded"
		if global {
			name = "user_g_rate_limit_exceeded"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := NewService(config.ModelConfig{}, nil)
				s.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 429, Request: req, Header: http.Header{"Retry-After": {"32"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"` + name + `"}}`))}, nil
				})
				ctx := s.withModelRequestContext(t.Context(), "agent-a", openCSGTestProfile("https://fixture.invalid"), nil)
				// A non-retrying title request must still notify all other callers.
				ctx = context.WithValue(ctx, titleRequestKey{}, true)
				start := time.Now()
				r, err := s.modelRequest(schedulerRequest(ctx, "agent-a", "alpha", "key"), false)
				if err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				admit := func(model string, budget time.Duration) error {
					release, err := s.scheduler.acquire(schedulerRequest(t.Context(), "agent-b", model, "key"), budget)
					if err == nil {
						release()
					}
					return err
				}
				if err := admit("alpha", time.Second); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("new request ignored cooldown")
				}
				if err := admit("beta", gatewayRetryBudget); err != nil {
					t.Fatal(err)
				}
				if global != (time.Since(start) >= 32*time.Second) {
					t.Fatal("cooldown scope incorrect")
				}
				if err := admit("alpha", gatewayRetryBudget); err != nil || time.Since(start) < 32*time.Second {
					t.Fatal("early retry")
				}
			})
		})
	}
}

func TestGatewayThirteenConcurrentAgents(t *testing.T) {
	var running, peak, calls atomic.Int32
	gate := make(chan struct{})
	full := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := running.Add(1)
		defer running.Add(-1)
		for prev := peak.Load(); prev < n; prev = peak.Load() {
			if peak.CompareAndSwap(prev, n) {
				break
			}
		}
		if calls.Add(1) == gatewayParallel {
			close(full)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-gate:
		case <-ctx.Done():
			return
		}
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"test\",\"status\":\"completed\"}}\n\n")
	}))
	defer gateway.Close()
	s := NewService(config.ModelConfig{}, nil)
	var group sync.WaitGroup
	for i := range 13 {
		group.Go(func() {
			profile := openCSGTestProfile(gateway.URL)
			r, err := s.Responses(WithTaskProfile(ctx, profile), "agent-"+strconv.Itoa(i), []byte(`{"stream":true,"input":"test"}`))
			if err != nil {
				t.Error(err)
				return
			}
			defer r.Body.Close()
			if _, err := io.ReadAll(r.Body); err != nil || r.StatusCode != 200 {
				t.Errorf("read %d: %v", r.StatusCode, err)
			}
		})
	}
	select {
	case <-full:
		time.Sleep(2 * gatewaySpacing)
	case <-ctx.Done():
		t.Error("concurrency gate not reached")
	}
	close(gate)
	group.Wait()
	if calls.Load() != 13 || peak.Load() != gatewayParallel {
		t.Fatalf("calls=%d peak=%d", calls.Load(), peak.Load())
	}
	t.Logf("13 agents completed, upstream peak=%d", peak.Load())
}

func TestGatewayWebsocketSharesHTTPCooldownAndReleasesOnDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var q gatewayScheduler
		req := schedulerRequest(ctx, "socket", "alpha", "key")
		g := gatewaySocket{scheduler: &q, request: req, active: map[string]func(){}}
		frame := func(msg string, send bool) {
			if err := g.frame(websocket.TextMessage, []byte(msg), send); err != nil {
				t.Fatal(err)
			}
		}
		frame(`{"type":"response.create"}`, true)
		frame(`{"type":"response.created","response":{"id":"abc"}}`, false)
		frame(`{"type":"response.failed","response":{"id":"abc","error":{"code":"user_g_rate_limit_exceeded","reset_seconds":31}}}`, false)
		now := time.Now()
		r, err := q.acquire(schedulerRequest(t.Context(), "http", "beta", "key"), gatewayRetryBudget)
		if err != nil || time.Since(now) != 31*time.Second {
			t.Fatalf("HTTP cooldown %v %v", time.Since(now), err)
		}
		r()
		frame(`{"type":"response.create"}`, true)
		cancel()
		synctest.Wait()
		time.Sleep(time.Second)
		synctest.Wait()
		if len(q.accounts) != 0 {
			t.Fatal("disconnected WebSocket leaked a slot")
		}
	})
}

func TestGatewayPartialSSEPausesNewRequestsWithoutReplaying(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewService(config.ModelConfig{}, nil)
		var calls atomic.Int32
		s.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			stream := "data: " + `{"type":"response.output_text.delta","delta":"partial"}` + "\n\ndata: " + `{"type":"response.failed","response":{"error":{"code":"user_g_rate_limit_exceeded","reset_seconds":32}}}` + "\n\n"
			return &http.Response{StatusCode: 200, Request: req, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream))}, nil
		})
		ctx := s.withModelRequestContext(t.Context(), "agent-a", openCSGTestProfile("https://fixture.invalid"), nil)
		r, err := s.modelRequest(schedulerRequest(ctx, "agent-a", "alpha", "key"), true)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || !strings.Contains(string(raw), "partial") || calls.Load() != 1 {
			t.Fatalf("partial stream replay or data loss: %v", err)
		}
		start := time.Now()
		release, err := s.scheduler.acquire(schedulerRequest(t.Context(), "agent-b", "beta", "key"), gatewayRetryBudget)
		if err != nil {
			t.Fatal(err)
		}
		release()
		if time.Since(start) != 32*time.Second {
			t.Fatalf("SSE reset ignored: %s", time.Since(start))
		}
	})
}

func TestGatewayRetryAtBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var scheduler gatewayScheduler
		var retry gatewayRetryQueue
		req := schedulerRequest(t.Context(), "agent", "model", "test")
		const remaining = 30 * time.Second
		delay, ok := retry.schedule(req, "user_g_rate_limit_exceeded", 1, remaining, remaining)
		if !ok || delay != remaining {
			t.Fatalf("lost reset window: %v %v", delay, ok)
		}
		scheduler.cooldown(req, "user_g_rate_limit_exceeded", delay)
		time.Sleep(delay)
		release, err := scheduler.acquire(req, remaining-delay)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if _, err = scheduler.acquire(req, 0); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waited after budget exhaustion: %v", err)
		}
	})
}
