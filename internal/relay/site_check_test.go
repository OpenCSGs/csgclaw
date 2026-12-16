package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPersonalSiteCheck(t *testing.T) {
	for _, tt := range []struct {
		status      int
		allow, want string
	}{
		{200, "GET, POST", "available"}, {200, "", "unknown"}, {404, "", "missing"}, {401, "", "login"}, {403, "", "denied"}, {429, "", "unknown"}, {503, "", "unknown"},
	} {
		t.Run(tt.want, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test" {
					t.Error("missing credentials")
				}
				switch {
				case r.Method == "GET" && r.URL.Path == "/api/v1/agent/instances":
					w.WriteHeader(tt.status)
					w.Write([]byte(`{"data":[]}`))
				case r.Method == "OPTIONS" && r.URL.Path == "/api/v1/relay/v1/agents":
					w.Header().Set("Allow", tt.allow)
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()
			if got := CheckPersonalSite(context.Background(), SiteCredentials{Site: srv.URL, Token: "test"}); got != tt.want {
				t.Fatalf("got %s", got)
			}
		})
	}
}

func TestPublicationBindingMismatch(t *testing.T) {
	for _, cred := range []SiteCredentials{{Site: "https://other.test", User: "alice"}, {Site: "https://original.test", User: "bob"}} {
		m := &Manager{boundSite: "https://original.test", boundUser: "alice", credentials: func() (SiteCredentials, error) { return cred, nil }}
		m.manifest.Site = m.boundSite
		if s := m.Status(context.Background(), "alpha"); !s.BindingMismatch || s.Configured || s.Site != m.boundSite {
			t.Fatalf("unexpected binding status: %+v", s)
		}
	}
}
