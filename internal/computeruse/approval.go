package computeruse

import (
	"os"
	"time"
)

const ApprovalExtension = time.Minute

// ApprovalWait is the initial response window for an in-chat desktop request.
func ApprovalWait() time.Duration {
	if wait, err := time.ParseDuration(os.Getenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT")); err == nil && wait > 0 {
		return wait
	}
	return 2 * time.Minute
}
