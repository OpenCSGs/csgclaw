// Package liveevent provides bounded, nonblocking delivery of replaceable
// snapshots to SSE clients. It is not an execution or persistence queue.
package liveevent

import "sync"

// Topic is usable without initialization. Each subscriber owns its own backlog.
type Topic[T any] struct {
	mu   sync.Mutex
	subs map[*Subscription[T]]struct{}
}

type Subscription[T any] struct {
	topic *Topic[T]
	ready chan struct{}
	queue []T
	gap   bool
}

func (t *Topic[T]) Subscribe() *Subscription[T] {
	s := &Subscription[T]{topic: t, ready: make(chan struct{}, 1), queue: make([]T, 0, 32)}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.subs == nil {
		t.subs = make(map[*Subscription[T]]struct{})
	}
	t.subs[s] = struct{}{}
	return s
}

func (s *Subscription[T]) Close() {
	s.topic.mu.Lock()
	defer s.topic.mu.Unlock()
	delete(s.topic.subs, s)
	s.queue = nil
}

func (s *Subscription[T]) Ready() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.ready
}

// Publish only replaces consecutive snapshots. Intervening appends, moves,
// deletions and other state transitions must keep their original order.
func (t *Topic[T]) Publish(v T, supersedes func(next, previous T) bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for s := range t.subs {
		n := len(s.queue)
		if n > 0 && supersedes(v, s.queue[n-1]) {
			s.queue[n-1] = v
			continue
		}
		if n == cap(s.queue) {
			// A new snapshot must never be silently discarded. Ask the
			// receiver to reload durable state even if no more events arrive.
			clear(s.queue)
			s.queue = s.queue[:0]
			s.gap = true
		}
		s.queue = append(s.queue, v)
		select {
		case s.ready <- struct{}{}:
		default:
		}
	}
}

// Drain swaps the batch under the lock. No network I/O runs on the publisher.
func (s *Subscription[T]) Drain(reuse []T) ([]T, bool) {
	s.topic.mu.Lock()
	defer s.topic.mu.Unlock()
	batch, gap := s.queue, s.gap
	clear(reuse)
	if cap(reuse) == 0 {
		reuse = make([]T, 0, cap(batch))
	}
	s.queue, s.gap = reuse[:0], false
	return batch, gap
}
