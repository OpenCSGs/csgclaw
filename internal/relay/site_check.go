package relay

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// CheckPersonalSite only reads the signed-in site's APIs. A proxy may not
// implement OPTIONS, so missing method information must not block registration.
func CheckPersonalSite(ctx context.Context, cred SiteCredentials) string {
	c, err := NewClient(cred.Site, cred.Token, nil)
	if err != nil {
		return "unknown"
	}
	var result struct {
		Data []any `json:"data"`
	}
	err = c.Request(ctx, http.MethodGet, "/api/v1/agent/instances?source=external&kind=runtime&per=1&page=1", "", nil, &result)
	if err != nil {
		var e *HTTPError
		if errors.As(err, &e) {
			switch e.Status {
			case http.StatusNotFound, http.StatusGone, http.StatusNotImplemented:
				return "missing"
			case http.StatusUnauthorized:
				return "login"
			case http.StatusForbidden:
				return "denied"
			}
		}
		return "unknown"
	}
	if result.Data == nil {
		return "unknown"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, ResolveRelayProxy(cred.Site)+"/v1/agents", nil)
	if err != nil || c.authenticate(req.Header) != nil {
		return "unknown"
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "unknown"
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 || resp.StatusCode == http.StatusMethodNotAllowed {
		for _, method := range strings.Split(resp.Header.Get("Allow"), ",") {
			if strings.TrimSpace(method) == http.MethodPost {
				return "available"
			}
		}
	}
	return "unknown"
}

// HasSiteBinding checks the local registration without contacting either site.
func (m *Manager) HasSiteBinding() bool {
	m.identityMu.Lock()
	defer m.identityMu.Unlock()
	return m.boundSite != ""
}
