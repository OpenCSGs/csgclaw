package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/relay"
)

const loginSitesPath = "/relay/v1/login-sites"

var loginSitesHTTPClient = &http.Client{
	Timeout: 8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type loginSite struct {
	ID      string                     `json:"id"`
	URL     string                     `json:"url"`
	Icon    string                     `json:"icon"`
	Locales map[string]loginSiteLocale `json:"locales"`
}

type loginSiteLocale struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

type loginSiteCatalog struct {
	Sites []loginSite `json:"sites"`
}

func (h *Handler) handleAuthLoginSites(w http.ResponseWriter, r *http.Request) {
	// The public catalog can be slow or briefly unreachable. Sign-in must not
	// depend on it: fall back to the built-in main site so the dialog always
	// offers a usable login target.
	catalog, err := fetchLoginSites(r.Context(), loginSitesHTTPClient, auth.DefaultOpenCSGBaseURL)
	if err != nil {
		catalog = defaultLoginSiteCatalog()
	}
	writeJSON(w, http.StatusOK, catalog)
}

// defaultLoginSiteCatalog is the offline catalog for the main OpenCSG site.
// It mirrors the shape of the public catalog so clients need no special case.
func defaultLoginSiteCatalog() loginSiteCatalog {
	return loginSiteCatalog{Sites: []loginSite{{
		ID:   "main",
		URL:  auth.DefaultOpenCSGBaseURL,
		Icon: "data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIyNCIgaGVpZ2h0PSIyNCIgdmlld0JveD0iMCAwIDI0IDI0IiBmaWxsPSJub25lIiBzdHJva2U9IiNlNWU3ZWIiIHN0cm9rZS13aWR0aD0iMS42Ij48Y2lyY2xlIGN4PSIxMiIgY3k9IjEyIiByPSI5Ii8+PHBhdGggZD0iTTMgMTJoMThNMTIgM2MzLjIgMy40IDMuMiAxNC42IDAgMThNMTIgM2MtMy4yIDMuNC0zLjIgMTQuNiAwIDE4Ii8+PC9zdmc+",
		Locales: map[string]loginSiteLocale{
			"zh": {Title: "OpenCSG 主站", Description: "使用 OpenCSG 账号登录并访问模型与社区服务。"},
			"en": {Title: "OpenCSG", Description: "Sign in with your OpenCSG account for models and community services."},
		},
	}}}
}

func fetchLoginSites(ctx context.Context, client relay.HTTPDoer, origin string) (loginSiteCatalog, error) {
	var catalog loginSiteCatalog
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+loginSitesPath, nil)
	if err != nil {
		return catalog, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return catalog, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return catalog, fmt.Errorf("login sites proxy returned HTTP %d", resp.StatusCode)
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return catalog, err
	}
	if len(body) > limit {
		return catalog, fmt.Errorf("login sites response exceeds %d bytes", limit)
	}
	if err := json.Unmarshal(body, &catalog); err != nil {
		return catalog, err
	}
	if len(catalog.Sites) == 0 {
		return catalog, fmt.Errorf("login sites catalog is empty")
	}
	seen := make(map[string]bool, len(catalog.Sites))
	for _, site := range catalog.Sites {
		origin, err := url.Parse(site.URL)
		if site.ID == "" || site.ID == "custom" || seen[site.ID] || err != nil || origin.Scheme != "https" ||
			origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" ||
			site.Locales["en"].Title == "" || site.Locales["zh"].Title == "" ||
			(!strings.HasPrefix(site.Icon, "data:image/svg+xml;base64,") && !strings.HasPrefix(site.Icon, "data:image/png;base64,")) {
			return catalog, fmt.Errorf("invalid login site")
		}
		seen[site.ID] = true
	}
	return catalog, nil
}
