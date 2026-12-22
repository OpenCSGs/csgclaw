package diagnostics

import "time"

// A write window starts with the first entry, so continuous activity cannot
// postpone persistence. A full batch, export or shutdown can wake it early.
// The owning store serializes start and wake under its queue lock.
type writeWindow struct {
	ready chan struct{}
}

func (w *writeWindow) start() {
	w.ready = make(chan struct{}, 1)
}
func (w *writeWindow) wake() {
	select {
	case w.ready <- struct{}{}:
	default:
	}
}
func (w *writeWindow) wait(delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-w.ready:
	case <-timer.C:
	}
}
