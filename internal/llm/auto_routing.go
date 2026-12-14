package llm

import (
	"crypto/sha256"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	routerSessionHeader = "CSG-Router-Session-Id"
	routerTurnHeader    = "CSG-Router-Turn-Id"
	maxAutoSessions     = 1024
)

var (
	routerSessionID = regexp.MustCompile(`^ses_[0-9a-fA-F]{32}$`)
	routerTurnID    = regexp.MustCompile(`^turn_[0-9a-fA-F]{32}$`)
)

type autoSessionKey struct {
	agent, provider, endpoint, session string
	credential                         [sha256.Size]byte
}

type autoRoutes struct {
	mu       sync.Mutex
	sessions map[autoSessionKey]*autoTurn
}

type autoTurn struct {
	nativeTurn        string
	lastUsed          time.Time
	mu                sync.Mutex
	sessionID, turnID string
}

// Bind once before the retry loop. A new native turn inherits only the
// conversation ID. Late responses still update their own turn object.
func (routes *autoRoutes) bind(req *http.Request) *autoTurn {
	native, _ := req.Context().Value(nativeRequestContextKey{}).(nativeRequestContext)
	if native.session == "" || native.turn == "" {
		// Without both identities only retries of this request may share IDs.
		return &autoTurn{}
	}
	meta, _ := req.Context().Value(modelRequestContextKey{}).(modelRequestContext)
	endpoint, ok := strings.CutSuffix(req.URL.String(), "/chat/completions")
	if !ok {
		endpoint = strings.TrimSuffix(req.URL.String(), "/responses")
	}
	key := autoSessionKey{
		agent: meta.agent, provider: meta.provider, endpoint: endpoint, session: native.session,
		credential: sha256.Sum256([]byte(req.Header.Get("Authorization"))),
	}
	routes.mu.Lock()
	defer routes.mu.Unlock()
	if routes.sessions == nil {
		routes.sessions = make(map[autoSessionKey]*autoTurn)
	}
	current := routes.sessions[key]
	if current == nil && len(routes.sessions) >= maxAutoSessions {
		routes.evictOldest()
	}
	if current == nil || current.nativeTurn != native.turn {
		next := &autoTurn{nativeTurn: native.turn}
		if current != nil {
			current.mu.Lock()
			next.sessionID = current.sessionID
			current.mu.Unlock()
		}
		current = next
		routes.sessions[key] = current
	}
	current.lastUsed = time.Now()
	return current
}

func (routes *autoRoutes) evictOldest() {
	var oldest autoSessionKey
	var first time.Time
	for k, turn := range routes.sessions {
		if first.IsZero() || turn.lastUsed.Before(first) {
			oldest, first = k, turn.lastUsed
		}
	}
	delete(routes.sessions, oldest)
}

func (turn *autoTurn) apply(headers http.Header) {
	turn.mu.Lock()
	defer turn.mu.Unlock()
	headers.Del(routerSessionHeader)
	headers.Del(routerTurnHeader)
	if turn.sessionID != "" {
		headers.Set(routerSessionHeader, turn.sessionID)
		if turn.turnID != "" {
			headers.Set(routerTurnHeader, turn.turnID)
		}
	}
}

func (turn *autoTurn) observe(headers http.Header) {
	session, id := headers.Get(routerSessionHeader), headers.Get(routerTurnHeader)
	if !routerSessionID.MatchString(session) || !routerTurnID.MatchString(id) {
		return
	}
	turn.mu.Lock()
	turn.sessionID, turn.turnID = session, id
	turn.mu.Unlock()
}
