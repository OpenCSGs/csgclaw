package llm

import (
	"context"
	"net"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/diagnostics"
)

func TestGatewayQueueReportedOnlyWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := diagnostics.New("")
		record := s.Begin("room", "msg", "", "agent", "turn")
		defer record.Finish("succeeded")
		got := make(chan string, 4)
		record.ObserveModelRequest(func(v diagnostics.ModelRequestStatus) { got <- v.State })
		record.Running()
		record.RuntimeRef("thread", "native", "")
		ctx := diagnostics.WithNativeLookup(t.Context(), s, "agent", "thread", "native")
		r := schedulerRequest(ctx, "test", "model", "fixture")
		r = r.WithContext(context.WithValue(ctx, modelRequestContextKey{}, modelRequestContext{id: "request", agent: "test", model: "model"}))
		var q gatewayScheduler
		first, err := q.acquire(r, gatewayRetryBudget)
		if err != nil {
			t.Fatal(err)
		}
		q.cooldown(r, "user_g_rate_limit_exceeded", 2*time.Second)
		first()
		release, err := q.acquire(r, gatewayRetryBudget)
		if err != nil {
			t.Fatal(err)
		}
		release()
		for _, want := range []string{"queued", "dispatched"} {
			select {
			case v := <-got:
				if v != want {
					t.Fatalf("got %s want %s", v, want)
				}
			default:
				t.Fatal("missing", want)
			}
		}
	})
}

func TestTransportFailureLabels(t *testing.T) {
	ctx := context.WithValue(t.Context(), modelExchangeKey{}, &modelExchange{})
	for _, test := range []struct {
		err  error
		want string
	}{
		{&net.DNSError{IsNotFound: true}, "dns"},
		{&net.OpError{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}, Err: syscall.ECONNREFUSED}, "local_refused"},
		{syscall.ECONNREFUSED, "refused"},
	} {
		if got := modelRequestFailure(ctx, nil, nil, test.err); got.Category != test.want {
			t.Errorf("got %q want %q", got.Category, test.want)
		}
	}
}
