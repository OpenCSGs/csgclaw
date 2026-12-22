package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/agentengine/contract"
	agentruntime "csgclaw/internal/runtime"
)

type sharedCall struct {
	name    string
	payload string
	release chan struct{}
}
type sharedFixture struct {
	t            *testing.T
	home, binary string
	ctx          context.Context
	calls        chan sharedCall
	endpoint     string
}

func newSharedFixture(t *testing.T) *sharedFixture {
	bin := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if bin == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY to run native Codex")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "host"))
	f := &sharedFixture{t: t, home: home, binary: bin, ctx: ctx, calls: make(chan sharedCall, 30)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["tools"] == nil {
			http.Error(w, "no tools", 404)
			return
		}
		payload, _ := json.Marshal(body)
		if r.Header.Get("Authorization") != "Bearer test-"+name {
			t.Errorf("incorrect model credentials for %s", name)
		}
		call := sharedCall{name, string(payload), make(chan struct{})}
		f.calls <- call
		select {
		case <-call.release:
		case <-ctx.Done():
			return
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"fixture\"}}\n\n")
		fmt.Fprintf(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"id\":\"msg-1\",\"content\":[{\"type\":\"output_text\",\"text\":\"reply-%s\"}]}}\n\n", name)
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5,\"total_tokens\":15}}}\n\n")
	}))
	t.Cleanup(func() { cancel(); server.Close() })
	f.endpoint = server.URL
	return f
}

func (f *sharedFixture) runtime(shared bool) *Runtime {
	d := Dependencies{BinaryProvider: fakeBinaryProvider{path: f.binary}, EventSink: NewEventSink(), DisableNativeMemory: true,
		AgentHome: func(id string) (string, error) { return filepath.Join(f.home, "agents", id), nil },
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			name := strings.TrimPrefix(h.RuntimeID, "rt-")
			return AgentRef{ID: "agent-" + name, Name: name, Instructions: "ROLE-" + name, Profile: f.profile(name)}, nil
		}}
	if shared {
		d.SharedHome = filepath.Join(f.home, "codex-shared")
	}
	rt := New(d)
	f.t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			f.t.Errorf("close: %v", err)
		}
	})
	return rt
}
func (f *sharedFixture) profile(name string) agentruntime.Profile {
	return agentruntime.Profile{Provider: "api", BaseURL: f.endpoint + "/" + name, APIKey: "test-" + name, ModelID: "gpt-5.4"}
}
func (f *sharedFixture) start(rt *Runtime, names ...string) {
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Go(func() {
			_, err := rt.New(f.ctx, agentruntime.Spec{RuntimeID: "rt-" + name, AgentID: "agent-" + name, AgentName: name, Profile: f.profile(name)})
			if err != nil {
				f.t.Errorf("start %s: %v", name, err)
			}
		})
	}
	wg.Wait()
	if f.t.Failed() {
		f.t.FailNow()
	}
}
func (f *sharedFixture) run(ctx context.Context, rt *Runtime, name, text string) <-chan contract.TurnResult {
	result := make(chan contract.TurnResult, 1)
	go func() {
		result <- rt.Conversation("rt-"+name).Run(ctx, contract.TurnRequest{
			ID: contract.TurnID(name + text), ConversationKey: "room:same", RuntimeMemory: &contract.RuntimeMemory{Binding: "test", Text: "PRIVATE-" + name},
			Input: []contract.InputPart{{Kind: contract.InputPartText, Text: text}},
		}, nil)
	}()
	return result
}
func (f *sharedFixture) next(result ...<-chan contract.TurnResult) sharedCall {
	var a, b <-chan contract.TurnResult
	if len(result) > 0 {
		a = result[0]
	}
	if len(result) > 1 {
		b = result[1]
	}
	select {
	case call := <-f.calls:
		return call
	case r := <-a:
		f.t.Fatalf("first ended early %s: %v", r.Status, r.Error)
	case r := <-b:
		f.t.Fatalf("second ended early %s: %v", r.Status, r.Error)
	case <-f.ctx.Done():
		f.t.Fatal(f.ctx.Err())
	}
	return sharedCall{}
}
func (f *sharedFixture) success(rt *Runtime, name, text string) sharedCall {
	result := f.run(f.ctx, rt, name, text)
	call := f.next(result)
	close(call.release)
	if r := <-result; r.Status != contract.TurnSucceeded || !strings.Contains(r.Output, "reply-"+name) {
		f.t.Fatalf("reply %s: %s %q %v", name, r.Status, r.Output, r.Error)
	}
	return call
}

func TestSharedNativeIsolationStopAndRecovery(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	f.start(rt, "alice", "bob")
	m := rt.sessionManager().(*appServerManager)
	a, b := m.liveSession("rt-alice"), m.liveSession("rt-bob")
	if a == nil || b == nil || a.cmd != b.cmd || a.appClient != b.appClient {
		t.Fatal("expected one shared app-server")
	}
	ctx, stop := context.WithCancel(f.ctx)
	defer stop()
	ra := f.run(ctx, rt, "alice", "first-alice")
	rb := f.run(f.ctx, rt, "bob", "first-bob")
	var calls = map[string]sharedCall{}
	for range 2 {
		call := f.next(ra, rb)
		calls[call.name] = call
	}
	for _, name := range []string{"alice", "bob"} {
		for _, prefix := range []string{"ROLE-", "PRIVATE-", "first-"} {
			if !strings.Contains(calls[name].payload, prefix+name) {
				t.Fatalf("%s missing %s", name, prefix)
			}
			for peer, val := range calls {
				if peer != name && strings.Contains(val.payload, prefix+name) {
					t.Fatalf("%s leaked to %s", prefix, peer)
				}
			}
		}
	}
	stop()
	if r := <-ra; r.Status != contract.TurnCanceled {
		t.Fatalf("cancel: %s %v", r.Status, r.Error)
	}
	if _, err := rt.Stop(f.ctx, agentruntime.Handle{RuntimeID: "rt-alice"}); err != nil {
		t.Fatal(err)
	}
	if !processAlive(b.cmd.Process.Pid) {
		t.Fatal("stopping one Agent killed its peer")
	}
	close(calls["bob"].release)
	if r := <-rb; r.Status != contract.TurnSucceeded || !strings.Contains(r.Output, "reply-bob") {
		t.Fatalf("peer: %s %v", r.Status, r.Error)
	}
	if _, err := rt.Start(f.ctx, agentruntime.Handle{RuntimeID: "rt-alice"}); err != nil {
		t.Fatal(err)
	}
	f.success(rt, "alice", "second-alice")
	pending := f.run(f.ctx, rt, "bob", "interrupted-bob")
	f.next(pending)
	if err := b.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if r := <-pending; r.Status != contract.TurnFailed || r.Error == nil || r.Error.Code != contract.ErrorRuntimeExited {
		t.Fatalf("crash: %s %v", r.Status, r.Error)
	}
	for {
		current := m.liveSession("rt-bob")
		if current != nil && current.cmd != b.cmd && m.liveSession("rt-alice") != nil {
			break
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-f.ctx.Done():
			t.Fatal("no automatic recovery")
		}
	}
	if len(f.calls) != 0 {
		t.Fatal("unexpected automatic replay")
	}
	call := f.success(rt, "bob", "after-crash")
	if !strings.Contains(call.payload, "first-bob") || strings.Contains(call.payload, "first-alice") {
		t.Fatal("wrong recovered history")
	}
}
func TestSharedNativeLazyMigration(t *testing.T) {
	f := newSharedFixture(t)
	if previous := os.Getenv("CSGCLAW_TEST_PREVIOUS_CODEX_BINARY"); previous != "" {
		f.binary = previous
	}
	old := f.runtime(false)
	f.start(old, "alice")
	f.success(old, "alice", "before-upgrade")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	f.binary = os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	rt := f.runtime(true)
	f.start(rt, "alice")
	target := filepath.Join(f.home, "codex-shared", "sessions")
	count := func() int {
		files, _ := filepath.Glob(filepath.Join(target, "*", "*", "*", "*.jsonl"))
		return len(files)
	}
	if count() != 0 {
		t.Fatal("eager history migration")
	}
	call := f.success(rt, "alice", "after-upgrade")
	if !strings.Contains(call.payload, "before-upgrade") {
		t.Fatal("lost legacy history")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if count() != 1 {
		t.Fatal("expected a single migrated thread")
	}
	restart := f.runtime(true)
	f.start(restart, "alice")
	call = f.success(restart, "alice", "restart")
	if !strings.Contains(call.payload, "after-upgrade") {
		t.Fatal("reimport overwrote new work")
	}
}

func TestSharedNativeConcurrentAgents(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	names := make([]string, 13)
	for i := range names {
		names[i] = fmt.Sprintf("worker%02d", i)
		skill := filepath.Join(f.home, "agents", "agent-"+names[i], hostStateDirName, homeDirName, "skills", names[i])
		if err := os.MkdirAll(skill, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: "+names[i]+"\ndescription: SKILL-"+names[i]+"\n---\nWorker skill"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	f.start(rt, names...)
	m := rt.sessionManager().(*appServerManager)
	jobs := map[string]<-chan contract.TurnResult{}
	calls := map[string]sharedCall{}
	first := m.liveSession("rt-" + names[0])
	for _, name := range names {
		l := m.liveSession("rt-" + name)
		if l.cmd != first.cmd {
			t.Fatal("more than one process")
		}
		jobs[name] = f.run(f.ctx, rt, name, "from-"+name)
	}
	for range names {
		call := f.next()
		if _, exists := calls[call.name]; exists {
			t.Fatal("duplicate request")
		}
		calls[call.name] = call
		for _, name := range names {
			for _, prefix := range []string{"ROLE-", "PRIVATE-", "from-", "SKILL-"} {
				if strings.Contains(call.payload, prefix+name) != (name == call.name) {
					t.Fatalf("%s isolation for %s failed on %s", prefix, name, call.name)
				}
			}
		}
	}
	firstID := "rt-" + names[0]
	if _, err := rt.Stop(f.ctx, agentruntime.Handle{RuntimeID: firstID}); err != nil {
		t.Fatal(err)
	}
	for _, name := range names[1:] {
		close(calls[name].release)
	}
	for _, name := range names {
		result := <-jobs[name]
		if name == names[0] {
			if result.Status == contract.TurnSucceeded {
				t.Fatal("stopped task completed")
			}
			continue
		}
		if result.Status != contract.TurnSucceeded || !strings.Contains(result.Output, "reply-"+name) {
			t.Fatalf("wrong reply to %s: %s %v", name, result.Status, result.Error)
		}
	}
	if h := rt.AppServerStatus(); h.Agents != 12 || h.Restarts != 0 || h.PID != first.cmd.Process.Pid {
		t.Fatalf("unexpected status %+v", h)
	}
	peer := m.liveSession("rt-" + names[1])
	peerIDs := peer.sessionIDs()
	if len(peerIDs) != 1 {
		t.Fatalf("unexpected thread count %v", peerIDs)
	}
	if _, err := rt.ReadNativeHistory(f.ctx, "rt-"+names[2], "room:same", peerIDs[0]); err == nil {
		t.Fatal("read a peer thread")
	}
	if _, err := m.Prompt(f.ctx, SessionHandle{RuntimeID: "rt-" + names[2]}, PromptRequest{SessionID: peerIDs[0], Prompt: []PromptContentBlock{TextBlock("wrong owner")}}); err == nil {
		t.Fatal("prompted a peer thread")
	}
	if err := rt.DeleteAgentHistory(f.ctx, "agent-"+names[0]); err != nil {
		t.Fatal(err)
	}
	f.success(rt, names[1], "after-delete")
}

func TestSharedNativeFirstPromptAfterCatalogRegistration(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	f.start(rt, "alice")
	// Platform tools can register after the process starts and even between
	// resolving an engine session and sending its first message.
	var revision uint64 = 1
	rt.SetAgentMCPRevisionSource(func(string) uint64 { return revision })
	id, err := rt.EnsureEngineSession(f.ctx, "rt-alice", "room:new")
	if err != nil {
		t.Fatal(err)
	}
	live := rt.liveAppServer("rt-alice")
	if live.mcpCatalogRevision != revision {
		t.Error("new thread started with stale tools")
	}
	revision++
	for range 2 {
		done := make(chan error, 1)
		go func() { done <- rt.Prompt(f.ctx, "rt-alice", id, "Reply done.") }()
		select {
		case err := <-done:
			t.Fatalf("prompt failed before model dispatch: %v", err)
		case call := <-f.calls:
			close(call.release)
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if _, pending := live.staleCatalogs[id]; pending {
		t.Fatal("pending catalog refresh was not applied")
	}
}

func TestSharedNativePartialRecovery(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	s := rt.sessionManager().(*appServerManager).shared
	s.probeEvery = 200 * time.Millisecond
	names := make([]string, 13)
	for i := range names {
		names[i] = fmt.Sprintf("test%d", i)
	}
	f.start(rt, names...)
	s.mu.Lock()
	live := s.manager.liveSession("rt-test0")
	file := filepath.Join(live.spec.RuntimeDir, sessionFileName)
	proc := s.current.host.cmd.Process
	s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	wait := func(state string, agents, pending int) {
		t.Helper()
		until := time.Now().Add(12 * time.Second)
		for {
			status := rt.AppServerStatus()
			if status.State == state && status.Agents == agents && status.PendingAgents == pending && status.Restarts == 1 && status.LastHeartbeat != nil {
				return
			}
			if time.Now().After(until) {
				t.Fatalf("status: %+v", status)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	wait("degraded", 12, 1)
	result := f.run(f.ctx, rt, "test1", "hello")
	call := f.next(result)
	close(call.release)
	if res := <-result; res.Error != nil {
		t.Fatal(res.Error)
	}
	if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	wait("ready", 13, 0)
}

func TestSharedNativeHistoryAfterReset(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	f.start(rt, "alice", "bob")
	f.success(rt, "alice", "first-alice")
	m := rt.sessionManager().(*appServerManager)
	old := m.liveSession("rt-alice").sessionIDs()[0]
	verify := func(rt *Runtime) {
		t.Helper()
		history, err := rt.ReadNativeHistory(f.ctx, "rt-alice", "room:same", old)
		if err != nil || history.Session != old || len(history.Turns) == 0 || !strings.Contains(history.Turns[0].Input, "first-alice") {
			t.Errorf("missing historical receipt: %v", err)
		}
		for _, other := range []struct{ runtime, key string }{{"rt-alice", "room:other"}, {"rt-bob", "room:same"}} {
			if _, err := rt.ReadNativeHistory(f.ctx, other.runtime, contract.ConversationKey(other.key), old); err == nil {
				t.Error("read a different conversation's thread")
			}
		}
	}
	verify(rt)
	if err := m.ResetConversationHistory(f.ctx, SessionHandle{RuntimeID: "rt-alice"}, "room:same"); err != nil {
		t.Fatal(err)
	}
	verify(rt)
	if strings.Contains(f.success(rt, "alice", "new-message").payload, "first-alice") {
		t.Fatal("historical binding became active again")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	rt = f.runtime(true)
	f.start(rt, "alice", "bob")
	verify(rt)
}
func TestSharedNativeClosesRoutingLifetimes(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	f.start(rt, "alice", "bob")
	m := rt.sessionManager().(*appServerManager)
	for _, name := range []string{"alice", "bob"} {
		live := m.liveSession("rt-" + name)
		id, err := m.EnsureEngineSession(f.ctx, SessionHandle{RuntimeID: "rt-" + name}, "room:same")
		if err != nil {
			t.Fatal(err)
		}
		w := &appServerTurnWaiter{}
		w.setTurnID("turn")
		live.setAppServerTurnContext(id, w, t.Context())
		_, _, route := live.routeContext(id, "turn")
		if route == nil {
			t.Fatal("missing route")
		}
		if name == "alice" {
			_, err = rt.Stop(f.ctx, agentruntime.Handle{RuntimeID: "rt-alice"})
		} else {
			err = live.cmd.Process.Kill()
		}
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-live.done:
		case <-f.ctx.Done():
			t.Fatal("session not retired")
		}
		select {
		case <-route.Done():
		case <-time.After(2 * time.Second):
			t.Errorf("route remained active after retiring %s", name)
		}
		if _, _, next := live.routeContext(id, "turn"); next != nil {
			t.Error("retired session admitted a new route")
		}
	}
}

func TestSharedNativeCallbackProxyBypass(t *testing.T) {
	f := newSharedFixture(t)
	rt := f.runtime(true)
	m := rt.sessionManager().(*appServerManager)
	spec := testAppServerSessionSpec(t.TempDir())
	spec.BinaryPath = f.binary
	spec.Profile.Env = map[string]string{"CSGCLAW_BASE_URL": "http://local-service.test:18080", "CSGCLAW_ACCESS_TOKEN": "fixture-secret"}
	if _, err := m.Start(f.ctx, spec); err != nil {
		t.Fatal(err)
	}
	env := m.liveSession(spec.RuntimeID).cmd.Env
	found := false
	for _, entry := range env {
		if strings.HasPrefix(strings.ToUpper(entry), "NO_PROXY=") && strings.Contains(entry, "local-service.test") {
			found = true
		}
		if strings.Contains(entry, "fixture-secret") {
			t.Fatal("Agent credential present on shared host")
		}
	}
	if !found {
		t.Fatal("callback host missing from NO_PROXY")
	}
}
