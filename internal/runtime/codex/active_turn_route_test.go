package codex

import (
	"context"
	"testing"
)

func TestAutoRouteRuntimeBinding(t *testing.T) {
	newSession := func() *liveSession {
		s := &liveSession{conversationSessions: map[string]string{"room": "thread"}, filePublishingThreads: map[string]bool{"thread": true}}
		w := &appServerTurnWaiter{}
		w.setTurnID("turn")
		s.setAppServerTurnContext("thread", w, t.Context())
		return s
	}
	first := newSession()
	turn, room, binding := first.routeContext("thread", "turn")
	if turn != t.Context() || room != "room" || binding == nil {
		t.Fatal("missing active binding")
	}
	if _, _, invalid := first.routeContext("thread", "other"); invalid != nil {
		t.Fatal("accepted wrong turn")
	}
	_, _, again := first.routeContext("thread", "turn")
	replacement := newSession()
	_, _, other := replacement.routeContext("thread", "turn")
	if again != binding || other == nil || other == binding {
		t.Fatal("runtime instance identity mismatch")
	}
	first.releaseRouteLocked("thread")
	if binding.Err() == nil || other.Err() != nil || len(first.routeBindings) != 0 {
		t.Fatal("reset affected wrong instance")
	}
	replacement.releaseRouteLocked("thread")
}

func TestAutoRouteRequiresUniqueManagedThread(t *testing.T) {
	s := &liveSession{conversationSessions: map[string]string{"room": "thread"}}
	w := &appServerTurnWaiter{}
	w.setTurnID("turn")
	s.setAppServerTurnContext("thread", w, t.Context())
	assertUnbound := func() {
		t.Helper()
		if turn, room, binding := s.routeContext("thread", "turn"); turn != nil || room != "" || binding != nil || len(s.routeBindings) != 0 {
			t.Fatal("unowned or ambiguous thread acquired a binding")
		}
	}
	assertUnbound()
	s.filePublishingThreads = map[string]bool{"thread": false}
	s.conversationSessions["other"] = "thread"
	assertUnbound()
}

func TestAutoRouteRuntimeRelease(t *testing.T) {
	for _, action := range []string{"replace", "reset", "stop"} {
		t.Run(action, func(t *testing.T) {
			withAppServerHelperCommand(t, "conversation-thread")
			spec := testAppServerSessionSpec(t.TempDir())
			manager := newAppServerManager(testAppServerManagerDeps())
			ctx := t.Context()
			if _, err := manager.Start(ctx, spec); err != nil {
				t.Fatal(err)
			}
			handle := SessionHandle{RuntimeID: spec.RuntimeID}
			defer manager.Stop(context.Background(), handle)
			thread, err := manager.EnsureSession(ctx, handle, "room")
			if err != nil {
				t.Fatal(err)
			}
			live := manager.liveSession(spec.RuntimeID)
			w := &appServerTurnWaiter{}
			w.setTurnID("turn")
			live.setAppServerTurnContext(thread, w, ctx)
			_, room, binding := live.routeContext(thread, "turn")
			if room != "room" || binding == nil || binding.Err() != nil {
				t.Fatal("missing binding on thread without file tools")
			}
			switch action {
			case "replace":
				var next string
				next, err = manager.EnsureEngineSession(ctx, handle, "room")
				if next == thread {
					t.Fatal("thread was not replaced")
				}
			case "reset":
				err = manager.ResetConversationHistory(ctx, handle, "room")
			case "stop":
				err = manager.Stop(ctx, handle)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, stale := live.routeContext(thread, "turn"); stale != nil {
				t.Fatal("released thread reacquired binding")
			}
			live.mu.Lock()
			defer live.mu.Unlock()
			if binding.Err() == nil || len(live.routeBindings) != 0 {
				t.Fatal("runtime retained a released route")
			}
		})
	}
}
