package llm

import (
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	routerSessionHeader = "CSG-Router-Session-Id"
	routerTurnHeader    = "CSG-Router-Turn-Id"
)

var (
	routerSessionID = regexp.MustCompile(`^ses_[0-9a-fA-F]{32}$`)
	routerTurnID    = regexp.MustCompile(`^turn_[0-9a-fA-F]{32}$`)
)

const maxRoutes = 4096

// Under capacity pressure, reclaim abandoned runtime turns after inactivity.
const routeIdleTimeout = time.Hour

var routeSecret = []byte(rand.Text())

func routeFingerprint(value string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, routeSecret)
	mac.Write([]byte(value))
	return [sha256.Size]byte(mac.Sum(nil))
}

type routeScopeKey struct{}
type routeScope struct {
	lifetime     context.Context
	conversation string
	binding      context.Context
}

// WithAutoRouteScope ties routing to the authenticated Agent and the native
// turn, which can span multiple HTTP requests including tool outputs.
func WithAutoRouteScope(ctx, lifetime context.Context, conversation string, binding context.Context) context.Context {
	scope := routeScope{}
	if lifetime != nil && strings.TrimSpace(conversation) != "" && binding != nil && binding.Done() != nil {
		scope = routeScope{lifetime, conversation, binding}
	}
	return context.WithValue(ctx, routeScopeKey{}, scope)
}

type routeKey struct {
	agent, conversation, thread string
	// DSH and direct calls have no runtime binding. Keep their independent
	// gateway accounts separate even when they share native thread IDs.
	direct routeIdentity
}

type routeIdentity struct {
	provider            string
	gateway, credential [sha256.Size]byte
	instance            <-chan struct{}
}

// Each Service retains one generation per conversation. Prefer idle sessions
// for eviction. Protect recently used active turns.
type autoRoutes struct {
	mu           sync.Mutex
	recent, idle list.List
	entries      map[routeKey]*list.Element
}

type routeEntry struct {
	key                       routeKey
	identity                  routeIdentity
	nativeTurn, session, turn string
	done                      <-chan struct{}
	stop                      func() bool
	idle                      *list.Element
	stopBinding               func() bool
	latest                    *autoRoute
	lastUsed                  time.Time
}

// Each exchange gets a distinct token, shared by its sequential retries.
// Pointer equality checks both the conversation generation and request version.
type autoRoute struct {
	entry *routeEntry
}

func (entry *routeEntry) finish() {
	if entry.stop != nil {
		entry.stop()
		entry.stop = nil
		entry.done = nil
	}
	entry.nativeTurn, entry.turn, entry.latest = "", "", nil
}

func (routes *autoRoutes) finish(elem *list.Element) {
	entry := elem.Value.(*routeEntry)
	entry.finish()
	if entry.idle == nil {
		entry.idle = routes.idle.PushFront(elem)
	}
}

func (routes *autoRoutes) reset(elem *list.Element) {
	entry := routes.recent.Remove(elem).(*routeEntry)
	entry.finish()
	if entry.idle != nil {
		routes.idle.Remove(entry.idle)
		entry.idle = nil
	}
	if entry.stopBinding != nil {
		entry.stopBinding()
		entry.stopBinding = nil
	}
	delete(routes.entries, entry.key)
}

func (routes *autoRoutes) bind(req *http.Request, exchange *modelExchange) *autoRoute {
	ctx := req.Context()
	native, _ := ctx.Value(nativeRequestContextKey{}).(nativeRequestContext)
	meta, _ := ctx.Value(modelRequestContextKey{}).(modelRequestContext)
	if !exchange.auto || ctx.Err() != nil {
		return nil
	}
	scope, scoped := ctx.Value(routeScopeKey{}).(routeScope)
	if !scoped {
		// Direct Service calls use the Agent ID and native thread. Without a
		// runtime completion signal, the next turn supersedes the previous one.
		scope.conversation = native.session
	}
	key := routeKey{agent: meta.agent, conversation: scope.conversation, thread: native.session}
	// Profile and managed gateway requests use a single bearer token.
	// Unknown schemes and ambiguous credentials cannot safely share state.
	scheme, auth, found := strings.Cut(req.Header.Get("Authorization"), " ")
	bearer := found && strings.EqualFold(scheme, "Bearer")
	// Auxiliary calls cannot establish an identity change. Leave the
	// conversation and its in-flight exchange untouched.
	if meta.provider == "" || !bearer || strings.TrimSpace(auth) == "" || len(req.Header.Values("Authorization")) != 1 {
		return nil
	}
	gateway, ok := routeGateway(req)
	if !ok {
		return nil
	}
	identity := routeIdentity{
		provider:   meta.provider,
		gateway:    gateway,
		credential: routeFingerprint(auth),
	}
	if scoped && scope.binding != nil {
		identity.instance = scope.binding.Done()
	} else {
		key.direct = identity
	}
	routes.mu.Lock()
	defer routes.mu.Unlock()
	// A missing or unverified turn may reuse IDs for retries of this
	// exchange only. Never insert these entries in the conversation cache.
	if strings.TrimSpace(meta.agent) == "" || strings.TrimSpace(native.session) == "" || strings.TrimSpace(native.turn) == "" || (scoped && scope.lifetime == nil) {
		token := exchange.route
		if token == nil || token.entry == nil || token.entry.identity != identity {
			token = &autoRoute{entry: &routeEntry{identity: identity}}
			token.entry.latest = token
			exchange.route = token
		}
		token.entry.apply(req.Header)
		return token
	}
	if scoped && scope.binding.Err() != nil {
		return nil
	}
	if scope.lifetime != nil && scope.lifetime.Err() != nil {
		return nil
	}
	elem := routes.entries[key]
	if prev := exchange.route; prev != nil {
		// A superseded exchange retries without IDs, even within the same
		// turn. It must neither borrow the winner's IDs nor publish a response.
		if prev.entry == nil || prev.entry.latest != prev || prev.entry.key != key || prev.entry.nativeTurn != native.turn {
			return nil
		}
		if prev.entry.identity == identity {
			routes.recent.MoveToFront(elem)
			if prev.entry.idle != nil {
				routes.idle.MoveToFront(prev.entry.idle)
			}
			prev.entry.lastUsed = time.Now()
			prev.entry.apply(req.Header)
			return prev
		}
	}
	// A disabled or evicted exchange must never recreate its binding on retry.
	token := &autoRoute{}
	exchange.route = token
	if elem != nil && elem.Value.(*routeEntry).identity != identity {
		routes.reset(elem)
		elem = nil
	}
	if elem == nil {
		if routes.recent.Len() >= maxRoutes {
			oldest := routes.recent.Back()
			if idle := routes.idle.Back(); idle != nil {
				oldest = idle.Value.(*list.Element)
			} else if time.Since(oldest.Value.(*routeEntry).lastUsed) < routeIdleTimeout {
				return nil
			}
			routes.reset(oldest)
		}
		if routes.entries == nil {
			routes.entries = make(map[routeKey]*list.Element)
		}
		elem = routes.recent.PushFront(&routeEntry{key: key, identity: identity})
		routes.entries[key] = elem
		if scoped {
			elem.Value.(*routeEntry).stopBinding = context.AfterFunc(scope.binding, func() {
				routes.mu.Lock()
				defer routes.mu.Unlock()
				if routes.entries[key] == elem {
					routes.reset(elem)
				}
			})
		}
	}
	routes.recent.MoveToFront(elem)
	entry := elem.Value.(*routeEntry)
	entry.lastUsed = time.Now()
	if entry.idle != nil {
		routes.idle.Remove(entry.idle)
		entry.idle = nil
	}
	var done <-chan struct{}
	if scope.lifetime != nil {
		done = scope.lifetime.Done()
	}
	if entry.nativeTurn != native.turn || entry.done != done {
		entry.finish()
		entry.nativeTurn = native.turn
		if done != nil {
			entry.done = done
			entry.stop = context.AfterFunc(scope.lifetime, func() {
				routes.mu.Lock()
				defer routes.mu.Unlock()
				if entry.done == done && entry.nativeTurn == native.turn {
					routes.finish(elem)
				}
			})
		}
	}
	if done == nil {
		entry.idle = routes.idle.PushFront(elem)
	}
	token.entry = entry
	entry.latest = token
	entry.apply(req.Header)
	return token
}

func (entry *routeEntry) apply(h http.Header) {
	if entry.session != "" {
		h.Set(routerSessionHeader, entry.session)
		if entry.turn != "" {
			h.Set(routerTurnHeader, entry.turn)
		}
	}
}

func (routes *autoRoutes) learn(ctx context.Context, token *autoRoute, h http.Header) {
	routes.mu.Lock()
	defer routes.mu.Unlock()
	entry := token.entry
	if entry.latest != token {
		return
	}
	scope, _ := ctx.Value(routeScopeKey{}).(routeScope)
	// Only the runtime lifetime ends the turn. A single HTTP timeout must
	// discard its response without erasing previously learned tool IDs.
	if ctx.Err() != nil || scope.lifetime != nil && (scope.lifetime.Err() != nil || scope.binding.Err() != nil) {
		return
	}
	sessions, turns := h.Values(routerSessionHeader), h.Values(routerTurnHeader)
	if len(sessions) != 1 || !routerSessionID.MatchString(sessions[0]) {
		return
	}
	if entry.session != sessions[0] {
		entry.session = sessions[0]
		entry.turn = ""
	}
	if len(turns) == 1 && routerTurnID.MatchString(turns[0]) {
		entry.turn = turns[0]
	}
}

// Responses and Chat Completions share a gateway only when their base
// path and query agree. Use the cache identity throughout a redirect.
func routeGateway(req *http.Request) ([sha256.Size]byte, bool) {
	if req == nil || req.URL == nil {
		return [sha256.Size]byte{}, false
	}
	path := req.URL.EscapedPath()
	base, ok := strings.CutSuffix(path, "/chat/completions")
	if !ok {
		base, ok = strings.CutSuffix(path, "/responses")
	}
	if !ok {
		// A redirect to the bare base path must not inherit model route IDs.
		return [sha256.Size]byte{}, false
	}
	return routeFingerprint(req.URL.Scheme + "://" + req.URL.Host + base + "?" + req.URL.RawQuery), true
}

func (route *autoRoute) matchesGateway(req *http.Request) bool {
	gateway, ok := routeGateway(req)
	return ok && route.entry.identity.gateway == gateway
}

// net/http copies custom headers across redirects. Keep gateway IDs scoped
// to the original gateway without changing the client's redirect policy.
func (route *autoRoute) redirectClient(client *http.Client) *http.Client {
	scoped := *client
	scoped.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !route.matchesGateway(next) {
			next.Header.Del(routerSessionHeader)
			next.Header.Del(routerTurnHeader)
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(next, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &scoped
}
