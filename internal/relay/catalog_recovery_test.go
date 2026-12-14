package relay

import (
	"context"
	"errors"
	"testing"
)

type unavailableCatalog struct {
	Community
	calls int
}

func (c *unavailableCatalog) List(context.Context) ([]CommunityInstance, error) {
	c.calls++
	return nil, errors.New("unavailable")
}
func TestCatalogBackoffIsolatedByLogin(t *testing.T) {
	m := &Manager{}
	c := &unavailableCatalog{}
	for _, token := range []string{"a", "a", "b"} {
		if _, err := m.listCommunity(t.Context(), c, "site", token); err == nil {
			t.Fatal("outage masked")
		}
	}
	if c.calls != 2 {
		t.Fatal(c.calls)
	}
}
