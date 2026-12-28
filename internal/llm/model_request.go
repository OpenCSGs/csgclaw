package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/diagnostics"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Across recovery loops in one exchange, credential refresh and replay
// retry the same endpoint. First use of a fallback protocol is a new
// attempt but not a retry. Never expose the path in usage diagnostics.
func (x *modelExchange) nextAttempt(path string) (uint64, int) {
	x.attemptMu.Lock()
	defer x.attemptMu.Unlock()
	if x.paths == nil {
		x.paths = make(map[string]struct{})
	}
	x.paths[path] = struct{}{}
	n := x.attempt.Add(1)
	return n, int(n) - len(x.paths)
}

func (s *Service) profileModelRequest(req *http.Request, stream bool, provider, baseURL string) (*http.Response, error) {
	if provider != agent.ProviderCSGHub {
		return s.modelRequest(req, stream)
	}
	// Anthropic-compatible requests normally carry an X-API-Key. The
	// built-in gateway authenticates the same account across protocols.
	if key := req.Header.Get("X-API-Key"); key != "" && req.Header.Get("Authorization") == "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Del("X-API-Key")
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s.sendGatewayRequest(&client, req, stream, func(rejected string) (string, error) {
		return s.retryOpenCSGKey(req.Context(), baseURL, rejected)
	})
}

// Chat and background generation share connection recovery here. Only failures
// known to precede model execution may be replayed. Once a response stream has
// been handed to a caller, its failures are never replayed by this layer.
func (s *Service) modelRequest(req *http.Request, stream bool) (*http.Response, error) {
	if s.managedGateway.matches(req) {
		return s.managedGatewayRequest(req, stream)
	}
	return s.modelRequestWithRecovery(s.client, req, stream)
}

func (s *Service) modelRequestWithRecovery(client *http.Client, req *http.Request, stream bool) (*http.Response, error) {
	attempts := 5
	if req.Context().Value(titleRequestKey{}) == true {
		// Title generation owns its two attempts and must not compete with
		// interactive turns by multiplying them at the transport layer.
		attempts = 1
	}
	original := req
	exchange, _ := req.Context().Value(modelExchangeKey{}).(*modelExchange)
	managed := exchange != nil && exchange.openCSG
	// A reconnect can itself hit a transient pre-stream error. The proxy
	// still owns recovery, subject to both the queue and reconnect budgets.
	var reconnectDeadline time.Time
	if managed && exchange.streamRetry != nil {
		reconnectDeadline = exchange.streamRetry.StreamRetryStart().Add(streamRecoveryBudget)
	}
	scheduled := managed || s.managedGateway.matches(req)
	if managed {
		// Preserve client policies, including the CSGHub gateway redirect guard.
		tracedClient := *client
		tracedClient.Transport = s.gatewayClient.Transport
		client = &tracedClient
	}
	connectionFailed := false
	var waited time.Duration
	remaining := func() (time.Duration, int64) {
		left, budget := gatewayRetryBudget-waited, gatewayRetryBudget
		if !reconnectDeadline.IsZero() {
			if until := time.Until(reconnectDeadline); until < left {
				left, budget = until, streamRecoveryBudget
			}
		}
		return left, int64(budget / time.Second)
	}
	var recovery diagnostics.ModelRequestStatus
	for attempt := 0; ; attempt++ {
		var release func()
		if scheduled {
			start := time.Now()
			var err error
			limit, budgetSeconds := remaining()
			if !reconnectDeadline.IsZero() && time.Until(reconnectDeadline) <= 0 {
				err = context.DeadlineExceeded
			} else {
				release, err = s.scheduler.acquire(req, limit)
			}
			if err != nil {
				if req.Body != nil {
					_ = req.Body.Close()
				}
				if exchange != nil && original.Context().Err() == nil {
					failure := modelRequestFailure(original.Context(), nil, nil, err)
					failure.Attempt, failure.MaxAttempts = attempt, attempts
					failure.RetryBudgetSeconds = budgetSeconds
					exchange.failure.Store(&failure)
				}
				return nil, err
			}
			waited += time.Since(start)
		}
		response, err := s.modelRequestAttempt(client, req, stream)
		if original.Context().Err() != nil {
			if release != nil {
				release()
			}
			return response, err
		}
		if err == nil && response.StatusCode < 400 {
			if release != nil {
				s.scheduler.trackResponse(req, response, release)
			}
			if recovery.State != "" {
				recovery.State, recovery.RetryAt = "recovered", nil
				recovery.GatewayRequestID = upstreamRequestID(response.Header)
				if body, ok := response.Body.(*observedModelBody); ok && body.stream {
					body.recovery = &recovery
				} else {
					diagnostics.ReportModelRequest(original.Context(), recovery)
				}
			}
			return response, nil
		}
		delay := 250 * time.Millisecond << attempt
		retry := false
		var retryAfter time.Duration
		waitLimitExceeded := false
		limit, budgetSeconds := remaining()
		canReplay := attempt < attempts-1 && (original.Body == nil || original.GetBody != nil)
		var body []byte
		if err != nil {
			var operation *net.OpError
			retry = canReplay && (transientTLSFailure(err.Error()) || errors.As(err, &operation) && operation.Op == "dial")
		} else if exchange != nil || canReplay && (response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests) {
			var readErr error
			body, readErr = peekModelError(response)
			if readErr != nil {
				if release != nil {
					release()
				}
				if exchange != nil {
					failure := modelRequestFailure(original.Context(), response, nil, readErr)
					exchange.failure.Store(&failure)
				}
				_ = response.Body.Close()
				return nil, readErr
			}
			var failure struct {
				Error modelErrorDetail `json:"error"`
			}
			decodeErr := json.Unmarshal(body, &failure)
			if response.StatusCode == http.StatusTooManyRequests {
				retryAfter = modelRetryAfter(response.Header.Get("Retry-After"), failure.Error.ResetSeconds, failure.Error.Message, time.Now())
				if scheduled {
					s.scheduler.cooldown(req, failure.Error.Code, max(time.Second<<attempt, retryAfter))
				}
				if canReplay && managed && !permanentRateLimit(failure.Error.Code) {
					delay, retry = s.retries.schedule(req, failure.Error.Code, attempt, retryAfter, limit)
					waitLimitExceeded = !retry
				} else if canReplay && decodeErr == nil && failure.Error.Code == "model_cooldown" && (connectionFailed || transientTLSFailure(failure.Error.LastUpstreamError)) {
					delay = max(delay, retryAfter)
					retry = delay <= 30*time.Second
				}
			} else if canReplay && response.StatusCode >= 500 && decodeErr == nil {
				retry = transientTLSFailure(failure.Error.Message)
			}
		}
		if release != nil {
			release()
		}
		if retry && delay > limit {
			retry = false
			waitLimitExceeded = true
		}
		status := modelRequestFailure(original.Context(), response, body, err)
		if !retry {
			status.Attempt, status.MaxAttempts = attempt+1, attempts
			if exchange != nil {
				// Quota errors and exhausted retries can carry a wait even
				// when the per-retry wait limit was never reached.
				status.RetryAfterSeconds = int64(math.Ceil(retryAfter.Seconds()))
				if waitLimitExceeded {
					if retryAfter > maxGatewayRetryWait {
						status.RetryWaitLimitSeconds = int64(maxGatewayRetryWait / time.Second)
					} else {
						status.RetryBudgetSeconds = budgetSeconds
					}
				}
				exchange.failure.Store(&status)
			}
			return response, err
		}
		retryAt := time.Now().Add(delay)
		status.State, status.Attempt, status.MaxAttempts, status.RetryAt = "retrying", attempt+2, attempts, &retryAt
		if status.RequestID != "" {
			diagnostics.ReportModelRequest(original.Context(), status)
			slog.InfoContext(original.Context(), "model request retry scheduled", "request_id", status.RequestID, "trace_id", modelTraceID(original.Context()), "gateway_request_id", status.GatewayRequestID, "category", status.Category, "source", status.Source, "attempt", status.Attempt, "max_attempts", attempts, "retry_at", status.RetryAt)
			recovery = status
		}
		connectionFailed = true
		if response != nil {
			_ = response.Body.Close()
		}
		if err := waitForModelRetry(original.Context(), delay); err != nil {
			return nil, err
		}
		waited += delay
		req = original.Clone(original.Context())
		if original.GetBody != nil {
			req.Body, err = original.GetBody()
			if err != nil {
				return nil, err
			}
		}
	}
}

const (
	maxGatewayRetryWait  = time.Minute
	gatewayRetryBudget   = 90 * time.Second
	streamRecoveryBudget = 5 * time.Minute
)

// Concurrent agents can receive different Retry-After values pointing at the
// same reset instant. Space retries for a shared account without serializing
// unrelated models or retaining credentials.
type gatewayRetryQueue struct {
	mu   sync.Mutex
	next map[[32]byte]time.Time
}

func (q *gatewayRetryQueue) schedule(req *http.Request, code string, attempt int, retryAfter, limit time.Duration) (time.Duration, bool) {
	base := time.Second << attempt
	delay := max(retryAfter, base)
	// The server's reset window and our total sleep budget are independent.
	// Allow spacing even at the very end of an accepted reset window.
	if retryAfter > maxGatewayRetryWait || delay > limit {
		return delay, false
	}
	// Add jitter after taking the maximum, even when the server dictates
	// the delay. Never shorten the server's requested wait.
	delay += min(max(0, limit-delay-gatewaySpacing), rand.N(min(delay/4, 2*time.Second)))
	if code != "user_g_rate_limit_exceeded" && code != "user_rate_limit_exceeded" {
		return delay, true
	}
	model := ""
	if code == "user_rate_limit_exceeded" {
		metadata, _ := req.Context().Value(modelRequestContextKey{}).(modelRequestContext)
		model = metadata.model
	}
	account := gatewayAccountKey(req)
	key := sha256.Sum256([]byte(string(account[:]) + "\x00" + code + "\x00" + model))
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	if q.next == nil {
		q.next = make(map[[32]byte]time.Time)
	}
	for k, at := range q.next {
		if !at.After(now) {
			delete(q.next, k)
		}
	}
	delay = max(delay, q.next[key].Sub(now))
	if delay > limit {
		return delay, false
	}
	q.next[key] = now.Add(delay + 250*time.Millisecond)
	return delay, true
}

type modelErrorDetail struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	LastUpstreamError string `json:"last_upstream_error"`
	ResetSeconds      int    `json:"reset_seconds"`
}

// A Responses stream may fail after HTTP 200, with the detail in a flat
// error event, error, or response.error.
func streamRetryAfter(header string, data []byte) int64 {
	var event struct {
		modelErrorDetail
		Error    *modelErrorDetail `json:"error"`
		Response struct {
			Error *modelErrorDetail `json:"error"`
		} `json:"response"`
	}
	_ = json.Unmarshal(data, &event)
	detail := &event.modelErrorDetail
	if event.Response.Error != nil {
		detail = event.Response.Error
	} else if event.Error != nil {
		detail = event.Error
	}
	return int64(math.Ceil(modelRetryAfter(header, detail.ResetSeconds, detail.Message, time.Now()).Seconds()))
}

func modelRetryAfter(header string, resetSeconds int, message string, now time.Time) time.Duration {
	const maxSeconds = math.MaxInt64 / int64(time.Second)
	delay := time.Duration(min(maxSeconds, int64(max(0, resetSeconds)))) * time.Second
	if seconds, ok := retryAfterSecondsFromMessage(message); ok {
		delay = max(delay, time.Duration(min(uint64(maxSeconds), seconds))*time.Second)
	}
	if seconds, err := strconv.ParseUint(strings.TrimSpace(header), 10, 64); err == nil {
		return max(delay, time.Duration(min(uint64(maxSeconds), seconds))*time.Second)
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(delay, at.Sub(now))
	}
	return delay
}

func retryAfterSecondsFromMessage(message string) (uint64, bool) {
	lower := strings.ToLower(strings.TrimSpace(message))
	const marker = "retry after "
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return 0, false
	}
	fields := strings.Fields(lower[idx+len(marker):])
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "second") {
		return 0, false
	}
	seconds, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, false
	}
	return seconds, true
}

func permanentRateLimit(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "insufficient_quota", "insufficient_balance", "token_plan_quota_exceeded", "billing_hard_limit_reached":
		return true
	default:
		return false
	}
}

func temporaryRateLimit(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "rate_limit_exceeded", "rate_limit_error", "queue_full", "capacity_exceeded", "user_rate_limit_exceeded", "user_g_rate_limit_exceeded", "model_cooldown", "upstream_rate_limit_exceeded", "too_many_requests":
		return true
	default:
		return false
	}
}

func transientTLSFailure(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "tls handshake") &&
		(strings.Contains(message, "eof") || strings.Contains(message, "connection reset") ||
			strings.Contains(message, "connection closed") || strings.Contains(message, "handshake timeout"))
}

func waitForModelRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Preserve the entire final error response, including bodies larger than the
// classification limit, for the existing protocol/error handlers.
func peekModelError(response *http.Response) ([]byte, error) {
	const limit = 16 << 10
	body := response.Body
	prefix, err := io.ReadAll(io.LimitReader(body, limit+1))
	// A truncated diagnostic must not turn a definitive 413 into a retryable
	// gateway error. Discard partial data and let the protocol handler map the status.
	if err != nil && response.StatusCode == http.StatusRequestEntityTooLarge {
		_ = body.Close()
		response.Body = http.NoBody
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	response.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(prefix), body), body}
	if len(prefix) > limit {
		return nil, nil
	}
	return prefix, nil
}
