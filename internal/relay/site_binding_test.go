package relay

import (
	"context"
	"testing"
)

func TestPublicationBindingMismatch(t *testing.T) {
	for _, cred := range []SiteCredentials{{Site: "https://other.test", User: "alice"}, {Site: "https://original.test", User: "bob"}} {
		m := &Manager{boundSite: "https://original.test", boundUser: "alice", credentials: func() (SiteCredentials, error) { return cred, nil }}
		m.manifest.Site = m.boundSite
		if !m.HasSiteBinding() {
			t.Fatal("expected a site binding")
		}
		if s := m.Status(context.Background(), "alpha"); !s.BindingMismatch || s.Configured || s.Site != m.boundSite {
			t.Fatalf("unexpected binding status: %+v", s)
		}
	}
}
