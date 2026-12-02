package modelprovider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAccountUsageEndpoints(t *testing.T) {
	for _, tc := range []struct{ preset, baseURL, want string }{
		{"deepseek", "https://api.deepseek.com/v1", "https://api.deepseek.com/user/balance"},
		{"minimax-plan", "https://api.minimax.cn/v1", "https://www.minimax.cn/v1/token_plan/remains"},
		{"minimax-plan", "https://api.minimax.io/v1", "https://www.minimax.io/v1/token_plan/remains"},
		{"minimax", "https://api.minimax.io/v1", ""},
		{"deepseek", "https://api.deepseek.com.example.com", ""},
		{"deepseek", "http://api.deepseek.com", ""},
	} {
		if got := accountUsageEndpoint(tc.preset, tc.baseURL); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.preset, tc.baseURL, got, tc.want)
		}
	}
}

func TestDecodeDeepSeekUsagePreservesZero(t *testing.T) {
	usage := decodeDeepSeekUsage(json.NewDecoder(strings.NewReader(`{"balance_infos":[{"currency":"CNY","total_balance":"0.00"}]}`)))
	if usage == nil || usage.Kind != "balance" || usage.Currency != "CNY" || usage.Remaining == nil || *usage.Remaining != 0 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}

func TestDecodeMiniMaxUsage(t *testing.T) {
	now := time.UnixMilli(1776370000000)
	for _, tc := range []struct {
		name, payload    string
		remaining, total float64
	}{
		{"percentage", `{"model_remains":[{"model_name":"MiniMax-M3","current_interval_remaining_percent":0,"current_interval_total_count":0,"end_time":1776373200000}]}`, 0, 100},
		{"legacy counts", `{"model_remains":[{"model_name":"MiniMax-M*","current_interval_usage_count":228,"current_interval_total_count":1500,"end_time":1776373200000}]}`, 228, 1500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := decodeMiniMaxUsage(json.NewDecoder(strings.NewReader(tc.payload)), now)
			if usage == nil || usage.Kind != "quota" || *usage.Remaining != tc.remaining || *usage.Total != tc.total ||
				usage.ResetAt != time.UnixMilli(1776373200000).UTC().Format(time.RFC3339) {
				t.Fatalf("unexpected usage: %+v", usage)
			}
		})
	}
}

func TestDecodeMiniMaxUsageSkipsUnavailableQuota(t *testing.T) {
	now := time.UnixMilli(1776370000000)
	for _, payload := range []string{
		`{"base_resp":{"status_code":1},"model_remains":[{"model_name":"MiniMax-M3","current_interval_remaining_percent":100}]}`,
		`{"model_remains":[{"model_name":"image-01","current_interval_remaining_percent":100}]}`,
		`{"model_remains":[{"model_name":"MiniMax-M3","current_interval_remaining_percent":100,"end_time":1776360000000}]}`,
		`{"model_remains":[{"model_name":"MiniMax-M3","current_interval_remaining_percent":-1,"current_interval_total_count":0}]}`,
	} {
		if usage := decodeMiniMaxUsage(json.NewDecoder(strings.NewReader(payload)), now); usage != nil {
			t.Fatalf("unexpected usage: %+v", usage)
		}
	}
}

func TestOpenCSGAccountBalance(t *testing.T) {
	for _, tc := range []struct {
		payload   string
		want      float64
		available bool
	}{
		{`{"data":{"balance":12345}}`, 123.45, true},
		{`{"data":{"balance":0}}`, 0, true},
		{`{"data":{"balance":-120}}`, -1.2, true},
		{`{"data":{"balance":null}}`, 0, false},
		{`{"data":{}}`, 0, false},
	} {
		usage := decodeOpenCSGUsage(json.NewDecoder(strings.NewReader(tc.payload)))
		if (usage != nil) != tc.available {
			t.Fatalf("%s: unexpected usage %v", tc.payload, usage)
		}
		if usage != nil && (*usage.Remaining != tc.want || usage.Currency != "CNY") {
			t.Fatalf("%s: unexpected CNY amount %v", tc.payload, *usage.Remaining)
		}
	}
}

func TestCSGHubLiteAccountBalance(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cloud/balance" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected account request: %s, authorization present: %t", r.URL.Path, r.Header.Get("Authorization") != "")
		}
		_, _ = io.WriteString(w, `{"balance":250,"user_uuid":"example"}`)
	}))
	defer server.Close()

	usage := LookupCSGHubLiteBalance(t.Context(), server.URL+"/v1")
	if usage == nil || *usage.Remaining != 2.5 || usage.Currency != "CNY" {
		t.Fatalf("unexpected Lite usage: %+v", usage)
	}
}

func TestCatalogUsageLookupReturnsBeforeRefresh(t *testing.T) {
	var cache AccountUsageCache
	started := make(chan struct{})
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	fetch := func() *AccountUsage {
		close(started)
		<-release
		return &AccountUsage{Kind: "balance"}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if got := cache.lookupCached(ctx, "account", false, fetch); got != nil {
		t.Fatalf("first lookup = %+v, want empty cache", got)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("background refresh did not start")
	}
	if got := cache.lookupCached(ctx, "account", false, fetch); got != nil {
		t.Fatalf("lookup during refresh = %+v, want empty cache", got)
	}
	finish()
	if got := cache.lookupCached(ctx, "account", true, fetch); got == nil || got.Kind != "balance" {
		t.Fatalf("completed refresh = %+v, want balance", got)
	}
	if got := cache.lookupCached(ctx, "account", false, fetch); got == nil || got.Kind != "balance" {
		t.Fatalf("cached lookup = %+v, want balance", got)
	}
}

func TestLiteCacheDropsExpiredBalanceOnSameEndpoint(t *testing.T) {
	var balance atomic.Int32
	balance.Store(250)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"balance":%d}`, balance.Load())
	}))
	defer server.Close()
	var cache AccountUsageCache
	assertBalance := func(want float64) {
		t.Helper()
		got := cache.LookupCSGHubLite(t.Context(), server.URL, true)
		if got == nil || got.Remaining == nil || *got.Remaining != want {
			t.Fatalf("Lite balance = %+v, want %v", got, want)
		}
	}
	assertBalance(2.50)
	balance.Store(700)
	key := sha256.Sum256([]byte("csghub-lite\x00" + server.URL))
	cache.mu.Lock()
	expires := cache.entries[key].expires
	cache.entries[key].expires = time.Now().Add(-time.Second)
	cache.mu.Unlock()
	if remaining := time.Until(expires); remaining <= 0 || remaining > liteUsageTTL {
		t.Fatalf("unexpected Lite cache duration %v", remaining)
	}
	if got := cache.LookupCSGHubLite(t.Context(), server.URL, false); got != nil {
		t.Fatalf("Lite returned an expired balance: %+v", got)
	}
	assertBalance(7)
}

func TestLiteRefreshStartsEarlyAndDoesNotBlockCatalog(t *testing.T) {
	var cache AccountUsageCache
	started := make(chan struct{})
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	old, updated := &AccountUsage{Kind: "balance", UpdatedAt: "old"}, &AccountUsage{Kind: "balance", UpdatedAt: "new"}
	var calls atomic.Int32
	fetch := func() *AccountUsage {
		if calls.Add(1) == 1 {
			return old
		}
		close(started)
		<-release
		return updated
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	const identity = "test-lite-prefetch"
	const ttl = liteUsageRefreshLead + 20*time.Millisecond
	if got := cache.lookupUsage(ctx, identity, true, ttl, fetch); got != old {
		t.Fatalf("initial balance = %+v", got)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("background refresh did not start before expiration")
	}
	if got := cache.lookupUsage(ctx, identity, false, ttl, fetch); got != old {
		t.Fatalf("catalog dropped a fresh balance during background refresh: %+v", got)
	}
	cache.mu.Lock()
	entry := cache.entries[sha256.Sum256([]byte(identity))]
	entry.previousExpires = time.Now().Add(-time.Second)
	cache.mu.Unlock()

	result := make(chan *AccountUsage, 1)
	go func() { result <- cache.lookupUsage(ctx, identity, false, ttl, fetch) }()
	select {
	case got := <-result:
		if got != nil {
			t.Fatalf("catalog returned the expired balance: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("catalog waited for the stalled refresh")
	}
	finish()
	// Reading the in-flight result explicitly waits for the shared request.
	select {
	case <-entry.done:
		if entry.usage != updated || calls.Load() != 2 {
			t.Fatalf("balance = %+v after %d calls", entry.usage, calls.Load())
		}
	case <-ctx.Done():
		t.Fatal("background refresh did not complete")
	}
}

func TestFetchOpenCSGUsage(t *testing.T) {
	periodEnd := time.Now().Add(time.Hour).Truncate(time.Second).UTC()
	active := fmt.Sprintf(`{"data":[{"latest_plan_version":{"plan_name":"Pro"},"latest_period":{"end_at":%d,"models_usage":[{"quota_tokens":100,"used_tokens":40},{"quota_request_count":20,"used_request_count":21}]}}]}`, periodEnd.Unix())
	available := strings.Replace(active, `"used_request_count":21`, `"used_request_count":10`, 1)
	for _, tc := range []struct {
		name      string
		status    int
		payload   string
		kind      string
		remaining float64
	}{
		{"active exhausted plan", http.StatusOK, active, "balance", 1.23},
		{"active exhausted plan with zero balance", http.StatusOK, active, "balance", 0},
		{"active exhausted plan with unavailable balance", http.StatusOK, active, "quota", 0},
		{"active plan with quota left", http.StatusOK, available, "quota", 10},
		{"empty list", http.StatusOK, `{"data":[]}`, "balance", 1.23},
		{"omitted list", http.StatusOK, `{"msg":"OK"}`, "balance", 1.23},
		{"null list", http.StatusOK, `{"data":null}`, "balance", 1.23},
		{"not found", http.StatusNotFound, "", "balance", 1.23},
		{"active without usage", http.StatusOK, `{"data":[{}]}`, "", 0},
		{"invalid response", http.StatusOK, `{"data":{}}`, "", 0},
		{"service error", http.StatusInternalServerError, "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var balanceCalls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("missing accounting bearer token")
				}
				switch req.URL.Path {
				case "/plan":
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.payload)
				case "/balance":
					balanceCalls.Add(1)
					switch tc.name {
					case "active exhausted plan with zero balance":
						fmt.Fprint(w, `{"data":{"balance":0}}`)
					case "active exhausted plan with unavailable balance":
						w.WriteHeader(http.StatusServiceUnavailable)
					default:
						fmt.Fprint(w, `{"data":{"balance":123}}`)
					}
				default:
					t.Errorf("unexpected endpoint %s", req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			usage := fetchOpenCSGUsage(context.Background(), server.Client(), server.URL+"/plan", server.URL+"/balance", "test-token")
			wantCalls := int32(0)
			if tc.kind == "balance" || tc.payload == active {
				wantCalls = 1
			}
			if calls := balanceCalls.Load(); calls != wantCalls {
				t.Errorf("account balance calls = %d, want %d", calls, wantCalls)
			}
			if tc.kind == "" {
				if usage != nil {
					t.Fatalf("expected unavailable usage, got %+v", usage)
				}
				return
			}
			if usage == nil || usage.Kind != tc.kind || usage.Remaining == nil || *usage.Remaining != tc.remaining {
				t.Fatalf("unexpected usage: %+v", usage)
			}
			if tc.kind == "quota" && (usage.Total == nil || *usage.Total != 20 || usage.Plan != "Pro" || usage.ResetAt != periodEnd.Format(time.RFC3339)) {
				t.Fatalf("unexpected plan details: %+v", usage)
			}
		})
	}
}
