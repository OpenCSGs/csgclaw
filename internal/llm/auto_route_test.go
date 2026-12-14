package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/config"
)

func TestAutoRouteHTTP(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const (
		session = "CSG-Router-Session-Id"
		turn    = "CSG-Router-Turn-Id"
		s1      = "ses_0123456789abcdef0123456789ABCDEF"
		s2      = "ses_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		t1      = "turn_11111111111111111111111111111111"
		t2      = "turn_22222222222222222222222222222222"
	)
	type step struct {
		wantS, wantT, replyS, replyT, mode string
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(session) != "" || r.Header.Get(turn) != "" {
			t.Error("redirect leaked gateway IDs")
		}
		w.Header().Set(session, s2)
		w.Header().Set(turn, t2)
		io.WriteString(w, "{}")
	}))
	defer other.Close()
	steps := make(chan step, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var st step
		select {
		case st = <-steps:
		default:
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		for key, want := range map[string]string{session: st.wantS, turn: st.wantT} {
			if got := r.Header.Get(key); got != want || r.Header.Values(key) != nil && want == "" {
				t.Errorf("%s %s = %q, want %q", r.URL.Path, key, got, want)
			}
		}
		var payload struct {
			Model      string
			Reasoning  struct{ Effort string }
			ChatEffort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if st.mode != "excluded" && (payload.Model != "auto" || payload.Reasoning.Effort+payload.ChatEffort != "high" || r.Header.Get("CSG-Router-Auto-Profile") != "quality") {
			t.Errorf("unexpected selection %+v", payload)
		}
		if st.mode == "redirect" {
			http.Redirect(w, r, other.URL+"/responses", http.StatusTemporaryRedirect)
			return
		}
		if st.mode == "disconnect" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			return
		}
		if st.replyS != "" {
			w.Header().Set(session, st.replyS)
		}
		if st.replyT != "" {
			w.Header().Set(turn, st.replyT)
		}
		if st.mode == "retry" {
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":{"message":"TLS handshake EOF"}}`)
			return
		}
		if st.mode == "truncate" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "4096")
			io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"fixture","status":"completed","output":[]}`)
	}))
	defer server.Close()
	base := server.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	svc := NewService(config.ModelConfig{}, sessionProfileFixture{base: base})
	call := func(agent, thread, id string, st step) {
		t.Helper()
		selection := contract.TurnModel{ModelID: "auto", AutoProfile: "quality", ReasoningEffort: "high"}
		if st.mode == "excluded" {
			selection.AutoProfile = ""
			if id == "fixed" {
				selection.ModelID = "model-b"
			}
		}
		ctx := WithSessionModel(WithNativeRequestMetadata(t.Context(), thread, id), selection)
		send := svc.Responses
		body := `{"input":"hello","stream":true}`
		if st.mode == "tool" {
			body = `{"input":[{"type":"function_call_output","call_id":"get_goal","output":"ok"}],"stream":true}`
		}
		if st.mode == "chat" {
			send = svc.ChatCompletionsStream
			body = `{"messages":[{"role":"user","content":"hello"}]}`
		}
		steps <- st
		if st.mode == "retry" {
			steps <- step{wantS: st.replyS, wantT: st.replyT}
		}
		resp, err := send(ctx, agent, []byte(body))
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("status %d", resp.StatusCode)
			}
		}
		if failed := st.mode == "truncate" || st.mode == "disconnect"; failed != (err != nil) {
			t.Fatalf("%s: error %v, want failure %v", st.mode, err, failed)
		}
		if len(steps) != 0 {
			t.Fatal("missing HTTP request")
		}
	}
	call("a", "one", "first", step{"", "", s1, t1, ""})
	call("a", "one", "first", step{s1, t1, "", "", "tool"})
	call("a", "one", "second", step{s1, "", s1, t2, ""})
	call("a", "one", "second", step{s1, t2, "", "", "tool"})
	call("a", "one", "second", step{s1, t2, s1 + "0", "turn_bad", "chat"})
	call("a", "one", "second", step{s1, t2, "", t1, ""})
	call("a", "one", "second", step{s1, t2, s2, "", ""})
	call("a", "one", "second", step{s2, "", "", "", ""})
	call("b", "one", "second", step{})
	call("a", "retry", "first", step{"", "", s1, t1, "retry"})
	call("a", "retry", "second", step{s1, "", s1, "turn_bad", ""})
	call("a", "retry", "second", step{s1, "", "", t1, ""})
	call("a", "retry", "second", step{s1, "", s1, t2, "chat"})
	call("a", "retry", "second", step{s1, t2, s1, "turn_bad", ""})
	call("a", "retry", "second", step{s1, t2, "", "", ""})
	call("a", "two", "second", step{"", "", "", t2, ""})
	call("a", "two", "second", step{"", "", s1[:35] + "g", t2, ""})
	call("a", "two", "second", step{"", "", "", "", "disconnect"})
	call("a", "two", "second", step{"", "", s1, t1, "truncate"})
	call("a", "two", "second", step{s1, t1, "", "", ""})
	call("a", "two", "second", step{s1, t1, "", "", "redirect"})
	call("a", "two", "second", step{s1, t1, "", "", ""})
	call("a", "two", "fixed", step{"", "", s2, t2, "excluded"})
	call("a", "", "second", step{"", "", s1, t1, ""})
	call("a", "", "second", step{})
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", "https://unrelated.invalid/v1")
	for range 2 {
		call("a", "two", "second", step{"", "", s2, t2, "excluded"})
	}
}

func TestAutoRouteLateResponse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const session = "ses_0123456789abcdef0123456789abcdef"
	const turn = "turn_22222222222222222222222222222222"
	started, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			close(started)
			<-release
			w.Header().Set("CSG-Router-Session-Id", "ses_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			w.Header().Set("CSG-Router-Turn-Id", "turn_11111111111111111111111111111111")
		case 2:
			w.Header().Set("CSG-Router-Session-Id", session)
			w.Header().Set("CSG-Router-Turn-Id", turn)
		case 3:
			if r.Header.Get("CSG-Router-Session-Id") != session || r.Header.Get("CSG-Router-Turn-Id") != turn {
				t.Error("late response replaced active routing IDs")
			}
		}
		io.WriteString(w, "{}")
	}))
	defer server.Close()
	base := server.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	svc := NewService(config.ModelConfig{}, sessionProfileFixture{base: base})
	send := func(id string) {
		ctx := withTestSessionModel(WithNativeRequestMetadata(t.Context(), "thread", id), "auto", "low")
		resp, err := svc.Responses(ctx, "agent", []byte(`{"input":"hello"}`))
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
	}
	done := make(chan struct{})
	go func() { defer close(done); send("old") }()
	select {
	case <-started:
	case <-done:
		t.Fatal("first request failed")
	}
	send("new")
	close(release)
	<-done
	send("new")
}

func TestAutoRouteInterleavedTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	type request struct {
		headers http.Header
		release chan int
	}
	arrivals := make(chan request)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pending := request{r.Header.Clone(), make(chan int)}
		select {
		case arrivals <- pending:
		case <-r.Context().Done():
			return
		}
		select {
		case id := <-pending.release:
			w.Header().Set(routerSessionHeader, fmt.Sprintf("ses_%032x", id))
			w.Header().Set(routerTurnHeader, fmt.Sprintf("turn_%032x", id))
			io.WriteString(w, "{}")
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	base := server.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	svc := NewService(config.ModelConfig{}, sessionProfileFixture{base: base})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := func(agent, room, thread string, want int) func(int) {
		t.Helper()
		call := WithAutoRouteScope(WithNativeRequestMetadata(ctx, thread, "turn"), ctx, room, ctx)
		call = withTestSessionModel(call, "auto", "low")
		body := `{"input":"hello"}`
		if want != 0 {
			body = `{"input":[{"type":"function_call_output","call_id":"tool","output":"ok"}]}`
		}
		done := make(chan error, 1)
		go func() {
			resp, err := svc.Responses(call, agent, []byte(body))
			if err == nil {
				err = resp.Body.Close()
			}
			done <- err
		}()
		var pending request
		select {
		case pending = <-arrivals:
		case err := <-done:
			t.Fatalf("request ended before gateway: %v", err)
		}
		checkRouteHeaders(t, pending.headers, want)
		return func(id int) {
			pending.release <- id
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	}
	first := start("a", "room", "one", 0)
	otherAgent := start("b", "room", "one", 0)
	otherThread := start("a", "room", "two", 0)
	otherRoom := start("a", "elsewhere", "one", 0)
	newer := start("a", "room", "one", 0)
	newer(4)
	otherRoom(5)
	otherThread(3)
	first(1)
	otherAgent(2)
	start("b", "room", "one", 2)(2)
	start("a", "room", "one", 4)(4)
	start("a", "room", "two", 3)(3)
	start("a", "elsewhere", "one", 5)(5)
}

func checkRouteHeaders(t *testing.T, h http.Header, id int) {
	t.Helper()
	for name, prefix := range map[string]string{routerSessionHeader: "ses_", routerTurnHeader: "turn_"} {
		values := h.Values(name)
		if id == 0 && len(values) != 0 || id != 0 && (len(values) != 1 || values[0] != fmt.Sprintf("%s%032x", prefix, id)) {
			t.Errorf("unexpected %s for route %d", name, id)
		}
	}
}

func routeRequest(ctx context.Context, thread, turn, gateway, account string) *http.Request {
	ctx = WithNativeRequestMetadata(ctx, thread, turn)
	ctx = context.WithValue(ctx, modelRequestContextKey{}, modelRequestContext{agent: "a", provider: "remote"})
	req := httptest.NewRequestWithContext(ctx, "POST", "https://"+gateway+".invalid/responses", nil)
	if account != "" {
		req.Header.Set("Authorization", "Bearer "+account)
	}
	return req
}

func TestAutoRouteLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var routes autoRoutes
		key := routeKey{agent: "a", conversation: "room", thread: "one"}
		reply := http.Header{}
		reply.Set(routerSessionHeader, fmt.Sprintf("ses_%032x", 1))
		reply.Set(routerTurnHeader, fmt.Sprintf("turn_%032x", 1))
		turn, end := context.WithCancel(t.Context())
		binding, reset := context.WithCancel(t.Context())
		scope := func() context.Context { return WithAutoRouteScope(t.Context(), turn, "room", binding) }
		req := routeRequest(scope(), "one", "old", "gw", "account")
		old := routes.bind(req, &modelExchange{auto: true})
		routes.learn(req.Context(), old, reply)
		end()
		synctest.Wait()
		entry := routes.entries[key].Value.(*routeEntry)
		if entry.turn != "" || entry.nativeTurn != "" || entry.latest != nil || entry.stop != nil || entry.session != reply.Get(routerSessionHeader) {
			t.Fatal("turn not released independently of session")
		}
		turn, cancel := context.WithCancel(t.Context())
		next := routeRequest(scope(), "one", "new", "gw", "account")
		active := routes.bind(next, &modelExchange{auto: true})
		if next.Header.Get(routerSessionHeader) != entry.session || next.Header.Get(routerTurnHeader) != "" {
			t.Fatal("new turn inherited wrong IDs")
		}
		cancel()
		go routes.learn(next.Context(), active, reply)
		synctest.Wait()
		if entry.turn != "" || entry.latest != nil || entry.session == "" {
			t.Fatal("canceled response restored turn")
		}
		turn, finish := context.WithCancel(t.Context())
		defer finish()
		reset()
		synctest.Wait()
		if len(routes.entries) != 0 || routes.idle.Len() != 0 {
			t.Fatal("reset retained session")
		}
		binding, reset = context.WithCancel(t.Context())
		defer reset()
		replacement, stop := context.WithCancel(t.Context())
		defer stop()
		for _, change := range []struct {
			gateway, account, query string
			instance                context.Context
		}{
			{"gw", "account", "", binding},
			{"gw", "other", "", binding},
			{"gw", "account", "", binding},
			{"other", "account", "", binding},
			{"gw", "account", "", binding},
			{"gw", "account", "tenant=two", binding},
			{"gw", "account", "", binding},
			{"gw", "account", "", replacement},
			{"gw", "account", "", binding},
		} {
			ctx := WithAutoRouteScope(t.Context(), turn, "room", change.instance)
			r := routeRequest(ctx, "one", "current", change.gateway, change.account)
			r.URL.RawQuery = change.query
			exchange := &modelExchange{auto: true}
			token := routes.bind(r, exchange)
			checkRouteHeaders(t, r.Header, 0)
			routes.learn(ctx, token, reply)
			retry := routeRequest(ctx, "one", "current", change.gateway, change.account)
			retry.URL.RawQuery = change.query
			routes.bind(retry, exchange)
			checkRouteHeaders(t, retry.Header, 1)
		}
		missing := routeRequest(scope(), "one", "current", "gw", "")
		auxiliary := routeRequest(scope(), "one", "title", "gw", "account")
		if routes.bind(missing, &modelExchange{auto: true}) != nil || routes.bind(auxiliary, &modelExchange{}) != nil {
			t.Fatal("auxiliary request acquired a binding")
		}
		checkRouteHeaders(t, missing.Header, 0)
		checkRouteHeaders(t, auxiliary.Header, 0)
		exchange := &modelExchange{auto: true}
		last := routeRequest(scope(), "one", "current", "gw", "account")
		routes.bind(last, exchange)
		checkRouteHeaders(t, last.Header, 1)
		winner := routeRequest(scope(), "one", "current", "gw", "account")
		current := &modelExchange{auto: true}
		token := routes.bind(winner, current)
		checkRouteHeaders(t, winner.Header, 1)
		retry := routeRequest(scope(), "one", "current", "gw", "account")
		if routes.bind(retry, exchange) != nil {
			t.Fatal("superseded retry acquired a binding")
		}
		checkRouteHeaders(t, retry.Header, 0)
		reset()
		synctest.Wait()
		routes.learn(last.Context(), token, reply)
		if routes.bind(retry, current) != nil || len(routes.entries) != 0 || routes.recent.Len() != 0 {
			t.Fatal("reset was undone by late response or retry")
		}
	})
}

func TestAutoRouteAbandonedTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var routes autoRoutes
		bind := func(thread string) *autoRoute {
			ctx := WithAutoRouteScope(t.Context(), t.Context(), thread, t.Context())
			return routes.bind(routeRequest(ctx, thread, "turn", "gw", "account"), &modelExchange{auto: true})
		}
		first := bind("first")
		for i := 1; i < maxRoutes; i++ {
			bind(fmt.Sprint(i))
		}
		if bind("new") != nil {
			t.Fatal("evicted a recent active turn")
		}
		time.Sleep(routeIdleTimeout)
		if bind("new") == nil || len(routes.entries) != maxRoutes || routes.entries[routeKey{agent: "a", conversation: "first", thread: "first"}] != nil || first.entry.stop != nil || first.entry.latest != nil {
			t.Fatal("abandoned turn was not released")
		}
	})
}

func TestAutoRouteCapacity(t *testing.T) {
	var routes autoRoutes
	ctx, end := context.WithCancel(t.Context())
	defer end()
	active := WithAutoRouteScope(ctx, ctx, "active", ctx)
	routes.bind(routeRequest(active, "active", "t", "gw", "account"), &modelExchange{auto: true})
	var oldest *autoRoute
	for i := range maxRoutes {
		token := routes.bind(routeRequest(ctx, fmt.Sprint(i), "t", "gw", "account"), &modelExchange{auto: true})
		if i == 0 {
			oldest = token
		}
	}
	if len(routes.entries) != maxRoutes || routes.recent.Len() != maxRoutes || routes.entries[routeKey{agent: "a", conversation: "active", thread: "active"}] == nil || routes.entries[oldest.entry.key] != nil {
		t.Fatal("LRU did not preserve active turn")
	}
}

func TestAutoRouteRequestTimeoutAndAuth(t *testing.T) {
	var routes autoRoutes
	ctx := WithAutoRouteScope(t.Context(), t.Context(), "room", t.Context())
	request := func() *http.Request { return routeRequest(ctx, "thread", "turn", "gw", "fixture") }
	first := request()
	token := routes.bind(first, &modelExchange{auto: true})
	reply := http.Header{}
	reply.Set(routerSessionHeader, fmt.Sprintf("ses_%032x", 1))
	reply.Set(routerTurnHeader, fmt.Sprintf("turn_%032x", 1))
	routes.learn(ctx, token, reply)
	for _, auth := range [][]string{{"Basic fixture"}, {"Bearer a", "Bearer b"}, {"Bearer "}} {
		req := request()
		req.Header["Authorization"] = auth
		if routes.bind(req, &modelExchange{auto: true}) != nil {
			t.Fatal("ambiguous or unsupported auth acquired binding")
		}
		checkRouteHeaders(t, req.Header, 0)
	}
	req := request()
	req.Header.Set("Authorization", "bearer fixture")
	deadline, cancel := context.WithCancel(req.Context())
	defer cancel()
	token = routes.bind(req.WithContext(deadline), &modelExchange{auto: true})
	checkRouteHeaders(t, req.Header, 1)
	cancel()
	reply.Set(routerSessionHeader, fmt.Sprintf("ses_%032x", 2))
	routes.learn(deadline, token, reply)
	next := request()
	routes.bind(next, &modelExchange{auto: true})
	checkRouteHeaders(t, next.Header, 1)
}
