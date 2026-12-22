package identity

import (
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

func TestNewIDUnderConcurrentFrozenClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var seen sync.Map
		for range 32 {
			go func() {
				for range 100 {
					id := NewID("msg-")
					raw, err := hex.DecodeString(strings.TrimPrefix(id, "msg-"))
					if !strings.HasPrefix(id, "msg-") || err != nil || len(raw) != 12 {
						t.Errorf("invalid id %q", id)
						return
					}
					if _, exists := seen.LoadOrStore(id, true); exists {
						t.Errorf("duplicate id %q", id)
						return
					}
				}
			}()
		}
		synctest.Wait()
	})
}
