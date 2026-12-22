package llm

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/diagnostics"
)

// One service serves all Agents. Bound live upstream requests, not turns:
// a turn waiting on a tool or sleeping before a retry holds no slot.
const (
	gatewayParallel      = 4
	gatewaySpacing       = 100 * time.Millisecond
	gatewayBackgroundAge = 10 * time.Second
)

type memoryRequestKey struct{}

type gatewayScheduler struct {
	mu       sync.Mutex
	accounts map[[32]byte]*gatewayAccount
}

type gatewayAccount struct {
	pending       []*gatewayTicket
	active        int
	background    bool
	byAgent       map[string]int
	next, blocked time.Time
	models        map[string]time.Time
	timer         *time.Timer
}

type gatewayTicket struct {
	agent, model string
	background   bool
	queued       time.Time
	ready        chan struct{}
	granted      bool
}

func gatewayAccountKey(req *http.Request) [32]byte {
	return sha256.Sum256([]byte(strings.ToLower(req.URL.Host) + "\x00" + req.Header.Get("Authorization") + "\x00" + req.Header.Get("X-API-Key")))
}

func (q *gatewayScheduler) acquire(req *http.Request, budget time.Duration) (func(), error) {
	ctx := req.Context()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	meta, _ := ctx.Value(modelRequestContextKey{}).(modelRequestContext)
	ticket := &gatewayTicket{agent: meta.agent, model: meta.model, background: ctx.Value(titleRequestKey{}) == true || ctx.Value(memoryRequestKey{}) == true, queued: time.Now(), ready: make(chan struct{})}
	key := gatewayAccountKey(req)
	q.mu.Lock()
	if q.accounts == nil {
		q.accounts = make(map[[32]byte]*gatewayAccount)
	}
	a := q.accounts[key]
	if a == nil {
		a = &gatewayAccount{byAgent: make(map[string]int), models: make(map[string]time.Time)}
		q.accounts[key] = a
	}
	a.pending = append(a.pending, ticket)
	q.dispatch(key, a)
	queued := !ticket.granted
	q.mu.Unlock()
	release := sync.OnceFunc(func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if ticket.granted {
			a.active--
			a.byAgent[ticket.agent]--
			if a.byAgent[ticket.agent] == 0 {
				delete(a.byAgent, ticket.agent)
			}
			if ticket.background {
				a.background = false
			}
		} else if i := slices.Index(a.pending, ticket); i >= 0 {
			a.pending = slices.Delete(a.pending, i, i+1)
		}
		q.dispatch(key, a)
	})
	// A retry can consume the entire waiting budget. It can still run now,
	// but it must never spend additional time waiting for a slot.
	if queued && budget <= 0 {
		release()
		return nil, context.DeadlineExceeded
	}
	if queued {
		finish := diagnostics.Measure(ctx, "model.gateway_queue", "csgclaw")
		timer := time.NewTimer(budget)
		defer timer.Stop()
		defer finish()
		// Do not turn normal spacing or background refreshes into UI events.
		var slow <-chan time.Time
		if !ticket.background && meta.id != "" && diagnostics.Enabled(ctx) {
			notice := time.NewTimer(time.Second)
			defer notice.Stop()
			slow = notice.C
		}
	waiting:
		for {
			select {
			case <-ticket.ready:
				break waiting
			case <-slow:
				slow = nil
				report := func(state string) {
					diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{State: state, Category: "gateway_queue", Source: "client", RequestID: meta.id})
				}
				report("queued")
				defer report("dispatched")
			case <-ctx.Done():
				release()
				return nil, ctx.Err()
			case <-timer.C:
				release()
				return nil, context.DeadlineExceeded
			}
		}
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Only account-scoped 429s freeze all models. Unknown and upstream errors
// keep their own retry policy. Never turn a quota error into a timed pause.
func (q *gatewayScheduler) cooldown(req *http.Request, code string, delay time.Duration) {
	if delay <= 0 {
		return
	}
	key := gatewayAccountKey(req)
	meta, _ := req.Context().Value(modelRequestContextKey{}).(modelRequestContext)
	q.mu.Lock()
	defer q.mu.Unlock()
	a := q.accounts[key]
	if a == nil {
		return
	}
	until := time.Now().Add(delay)
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "user_g_rate_limit_exceeded":
		if until.After(a.blocked) {
			a.blocked = until
		}
	case "user_rate_limit_exceeded", "capacity_exceeded", "queue_full", "model_cooldown", "upstream_rate_limit_exceeded":
		if until.After(a.models[meta.model]) {
			a.models[meta.model] = until
		}
	default:
		return
	}
	q.dispatch(key, a)
}

// Called under q.mu. One timer per account covers both spacing and all
// cooldowns. Prefer interactive work and the least represented Agent,
// preserving FIFO for ties. Old background work can age into priority.
func (q *gatewayScheduler) dispatch(key [32]byte, a *gatewayAccount) {
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	now := time.Now()
	next := a.next
	if a.blocked.After(next) {
		next = a.blocked
	}
	for model, until := range a.models {
		if !until.After(now) {
			delete(a.models, model)
		}
	}
	var wake time.Time
	if len(a.pending) == 0 && a.active == 0 {
		wake = next
		for _, until := range a.models {
			if until.After(wake) {
				wake = until
			}
		}
		if !wake.After(now) {
			delete(q.accounts, key)
			return
		}
	} else if len(a.pending) > 0 && a.active < gatewayParallel {
		best, priority := -1, 0
		for i, t := range a.pending {
			if t.background && a.background {
				continue
			}
			at := next
			if a.models[t.model].After(at) {
				at = a.models[t.model]
			}
			if at.After(now) {
				if wake.IsZero() || at.Before(wake) {
					wake = at
				}
				continue
			}
			score := a.byAgent[t.agent]
			if t.background && now.Sub(t.queued) < gatewayBackgroundAge {
				score += gatewayParallel
			}
			if best < 0 || score < priority {
				best, priority = i, score
			}
		}
		if best >= 0 {
			t := a.pending[best]
			a.pending = slices.Delete(a.pending, best, best+1)
			a.active++
			a.byAgent[t.agent]++
			if t.background {
				a.background = true
			}
			a.next = now.Add(gatewaySpacing)
			t.granted = true
			close(t.ready)
			if len(a.pending) > 0 && a.active < gatewayParallel {
				wake = a.next
			} else {
				wake = time.Time{}
			}
		}
	}
	if !wake.IsZero() {
		var timer *time.Timer
		timer = time.AfterFunc(time.Until(wake), func() {
			q.mu.Lock()
			defer q.mu.Unlock()
			if a.timer == timer {
				q.dispatch(key, a)
			}
		})
		a.timer = timer
	}
}

type gatewayFrameError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Reset   int    `json:"reset_seconds"`
}

type gatewayFrame struct {
	Type     string            `json:"type"`
	ID       string            `json:"response_id"`
	Error    gatewayFrameError `json:"error"`
	Response struct {
		ID    string            `json:"id"`
		Error gatewayFrameError `json:"error"`
	} `json:"response"`
}

func (q *gatewayScheduler) observeFrame(req *http.Request, frame gatewayFrame) {
	failure := frame.Error
	if failure.Code == "" {
		failure = frame.Response.Error
	}
	if failure.Code == "" {
		return
	}
	delay := modelRetryAfter("", failure.Reset, failure.Message, time.Now())
	q.cooldown(req, failure.Code, max(delay, time.Second))
}

// Keep a stream's slot through its terminal event, EOF, Close or cancellation.
// HTTP 200 streams may report limits in-band after some output was delivered.
func (q *gatewayScheduler) trackResponse(req *http.Request, resp *http.Response, release func()) {
	stop := context.AfterFunc(req.Context(), release)
	body, ok := resp.Body.(*observedModelBody)
	if !ok {
		body = &observedModelBody{ReadCloser: resp.Body, stream: strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")}
		resp.Body = body
	}
	body.release = func() {
		stop()
		body.mu.Lock()
		data := body.errorEvent
		body.mu.Unlock()
		var frame gatewayFrame
		if len(data) > 0 && json.Unmarshal(data, &frame) == nil {
			q.observeFrame(req, frame)
		}
		release()
	}
}
