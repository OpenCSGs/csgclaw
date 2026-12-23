package llm

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/modelprovider"
)

// WorkerGateway is scoped to one enrolled Computer. Only the operator template
// selects the destination. A release can change the model, never the origin.
type WorkerGateway struct {
	base    string
	current atomic.Pointer[workerSelection]
}

type workerSelection struct {
	agent   string
	profile agents.AgentProfile
}

var gatewayLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func NewWorkerGateway(base string) (*WorkerGateway, error) {
	base = strings.TrimSuffix(base, "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(base, "#") || u.RawPath != "" || path.Clean(u.Path) != u.Path || !strings.HasSuffix(u.Path, "/v1") {
		return nil, errors.New("Worker requires the public HTTPS AI Gateway base URL ending in /v1")
	}
	host := strings.ToLower(u.Hostname())
	if len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil || strings.HasSuffix(u.Host, ":") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".svc") || strings.HasSuffix(host, ".cluster.local") || strings.HasSuffix(host, ".localhost") {
		return nil, errors.New("Worker requires an external AI Gateway hostname")
	}
	for _, label := range strings.Split(host, ".") {
		if !gatewayLabel.MatchString(label) {
			return nil, errors.New("invalid Worker AI Gateway hostname")
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("invalid Worker AI Gateway port")
		}
	}
	return &WorkerGateway{base: base}, nil
}

// Service uses the normal protocol and streaming machinery without user key
// discovery, refresh on 401, or redirects to a different credential policy.
func (g *WorkerGateway) Service(defaults config.ModelConfig) *Service {
	s := NewService(defaults, nil)
	s.workerGateway = g
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s
}

var workerModelID = regexp.MustCompile(`^[a-zA-Z0-9_./:-]{1,160}$`)

// Assign atomically replaces the previous release, including its Auto tier.
func (g *WorkerGateway) Assign(id, model, tier string) error {
	if strings.TrimSpace(id) == "" || !workerModelID.MatchString(model) || (tier != "" && (model != modelprovider.OpenCSGAutoModel || !config.ValidAutoRoutingProfileID(tier))) {
		return errors.New("invalid published Worker model")
	}
	p := agents.AgentProfile{Provider: agents.ProviderAPI, ModelProviderID: agents.ModelProviderIDOpenCSG,
		BaseURL: g.base, APIKey: "csghub-egress-injected", ModelID: model, ProfileComplete: true}
	if tier != "" {
		p.Headers = modelprovider.OpenCSGAutoProfileHeaders(nil, tier)
	}
	g.current.Store(&workerSelection{agent: agents.CanonicalID(id), profile: p})
	return nil
}

func (g *WorkerGateway) profile(id string) (agents.AgentProfile, error) {
	current := g.current.Load()
	if current == nil || current.agent != agents.CanonicalID(id) {
		return agents.AgentProfile{}, &HTTPError{Status: http.StatusForbidden, Message: "no published Worker model for this Agent"}
	}
	return current.profile, nil
}
