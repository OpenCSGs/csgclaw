// Package issue owns the local editing-lease policy, independent of IM and MCP.
package issue

import (
	"errors"
	"time"
)

var ErrLost = errors.New("the lease was lost. Stop work and inspect the issue")

type Activity struct {
	LastUse time.Time
	Running bool
	Remote  bool
	Enabled bool
}

func (a Activity) Renew(now time.Time) bool {
	if !a.Enabled {
		return false
	}
	if a.Running {
		return true
	}
	idle := 30 * time.Minute
	if a.Remote {
		idle = time.Hour
	}
	return now.Sub(a.LastUse) < idle
}
