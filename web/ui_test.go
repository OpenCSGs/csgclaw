package webui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestOnboardingGuideServesWithoutRedirectAndUsesExternalScript(t *testing.T) {
	assets := os.DirFS("packages/app/public")
	handler := spaHandler{fsys: assets, files: http.FileServer(http.FS(assets))}
	for _, route := range []string{"/onboarding-guide/guide.html?locale=en&embedded=1", "/onboarding-guide/guide.js", "/onboarding-guide/i18n.js"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" {
			t.Fatalf("%s: status=%d location=%q", route, rec.Code, rec.Header().Get("Location"))
		}
		if strings.Contains(route, ".html") {
			body := rec.Body.String()
			if !strings.Contains(body, `<script src="guide.js"></script>`) || strings.Contains(body, "<script>") {
				t.Fatal("guide must load its interactions from a same-origin external script")
			}
			if strings.Index(body, `<script src="i18n.js"></script>`) < 0 || strings.Index(body, `<script src="i18n.js"></script>`) > strings.Index(body, `<script src="guide.js"></script>`) {
				t.Fatal("guide must load translations before its interactions")
			}
		} else if strings.HasSuffix(route, "/guide.js") && !strings.Contains(rec.Body.String(), "function exitGuide()") {
			t.Fatal("guide script did not contain the exit handler")
		}
	}
}

func TestHTMLPreviewHasItsOwnSandboxPolicy(t *testing.T) {
	assets := os.DirFS("packages/app/public")
	handler := spaHandler{fsys: assets, files: http.FileServer(http.FS(assets))}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			rec := httptest.NewRecorder()
			// Model the outer desktop renderer middleware's application policy.
			rec.Header().Set("Content-Security-Policy", "script-src 'self'; frame-ancestors 'none'")
			rec.Header().Set("X-Frame-Options", "DENY")
			handler.ServeHTTP(rec, httptest.NewRequest(method, "/html-preview.html", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != "sandbox allow-scripts allow-forms; frame-ancestors 'self'; object-src 'none'" {
				t.Fatalf("preview policy = %q", got)
			}
			if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" || rec.Header().Get("Cache-Control") != "no-cache" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatalf("preview headers = %v", rec.Header())
			}
			if method == http.MethodHead && rec.Body.Len() != 0 {
				t.Fatal("HEAD must not return preview content")
			}
		})
	}
}

func TestHandlerServesIndexForSPARoutes(t *testing.T) {
	requireBuiltWebAssets(t)

	handler := Handler()
	for _, route := range []string{
		"/",
		"/computer",
		"/teams/team-1",
		"/rooms/room-1",
		"/channels/room-1",
		"/dms/dm-1",
	} {
		t.Run(route, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if !strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
				t.Fatalf("body does not look like index.html: %q", rec.Body.String())
			}
		})
	}
}

func TestProfileLinksRedirectToHashRoutes(t *testing.T) {
	assets := os.DirFS("packages/app/public")
	handler := spaHandler{fsys: assets, files: http.FileServer(http.FS(assets))}
	for _, tc := range []struct{ path, want string }{
		{"/agents/agent-manager?tab=profile", "/deployment/#/agents/agent-manager?tab=profile"},
		{"/agent/agent-worker/", "/deployment/#/agent/agent-worker"},
		{"/templates/agentichub%2Freviewer", "/deployment/#/templates/agentichub%2Freviewer"},
		{"/templates/local.Reviewer", "/deployment/#/templates/local.Reviewer"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			http.StripPrefix("/deployment", handler).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/deployment"+tc.path, nil))
			if rec.Code != http.StatusTemporaryRedirect {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusTemporaryRedirect)
			}
			base, _ := url.Parse("http://localhost/deployment" + tc.path)
			target, err := base.Parse(rec.Header().Get("Location"))
			if err != nil || target.String() != "http://localhost"+tc.want {
				t.Fatalf("redirect to %v, %v; want %s", target, err, tc.want)
			}
		})
	}
}

func TestHandlerServesAssetsAndKeepsMissingAssetsNotFound(t *testing.T) {
	requireBuiltWebAssets(t)

	handler := Handler()

	index := httptest.NewRecorder()
	handler.ServeHTTP(index, httptest.NewRequest(http.MethodGet, "/", nil))
	if index.Code != http.StatusOK {
		t.Fatalf("index status = %d, want %d", index.Code, http.StatusOK)
	}

	assets := assetPaths(index.Body.String())
	if len(assets) == 0 {
		t.Fatal("index.html does not reference any local assets")
	}
	for _, asset := range assets {
		t.Run(asset, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want %d", asset, rec.Code, http.StatusOK)
			}
			if strings.Contains(rec.Body.String(), `<div id="root"></div>`) {
				t.Fatalf("%s returned index.html", asset)
			}
		})
	}

	for _, missing := range []string{"/missing.js", "/assets/missing.js"} {
		t.Run(missing, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, missing, nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want %d", missing, rec.Code, http.StatusNotFound)
			}
		})
	}
}

func TestHandlerSetsCacheHeaders(t *testing.T) {
	requireBuiltWebAssets(t)

	handler := Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("index Cache-Control = %q, want no-cache", got)
	}

	for _, asset := range assetPaths(rec.Body.String()) {
		if !strings.HasPrefix(asset, "/assets/") {
			continue
		}
		assetRec := httptest.NewRecorder()
		handler.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, asset, nil))
		if got := assetRec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("%s Cache-Control = %q, want immutable asset caching", asset, got)
		}
		return
	}
	t.Fatal("index.html does not reference a Vite assets file")
}

func TestHandlerReportsMissingWebBuild(t *testing.T) {
	if builtWebAssets() {
		t.Skip("web/static-dist is built")
	}

	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if body := rec.Body.String(); !strings.Contains(body, "make build-web") {
		t.Fatalf("body = %q, want make build-web hint", body)
	}
}

func requireBuiltWebAssets(t *testing.T) {
	t.Helper()
	if !builtWebAssets() {
		t.Skip("web/static-dist is not built; run make build-web")
	}
}

func builtWebAssets() bool {
	return fileExists(staticFiles, "static-dist/index.html")
}

var htmlAssetPattern = regexp.MustCompile(`(?:src|href)=["']([^"']+)["']`)

func assetPaths(index string) []string {
	matches := htmlAssetPattern.FindAllStringSubmatch(index, -1)
	seen := map[string]bool{}
	var paths []string
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		value := strings.TrimSpace(match[1])
		if value == "" || value == "/" || strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "data:") {
			continue
		}
		if strings.HasPrefix(value, "#") {
			continue
		}
		value = strings.TrimPrefix(value, "./")
		if !strings.HasPrefix(value, "/") {
			value = "/" + value
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		paths = append(paths, value)
	}
	return paths
}
