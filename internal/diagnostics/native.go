package diagnostics

import (
	"encoding/json"
	"slices"
	"time"
)

// NativeSpan imports a separately clocked native observation. It may arrive
// after delivery; its identity makes OTLP retries idempotent. It never changes
// the measured CSGClaw boundaries or interprets async idle time as CPU time.
func (r *Record) NativeSpan(id, name, category, trace, parent string, start, end time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if _, duplicate := r.nativeIDs[id]; duplicate {
		r.mu.Unlock()
		return
	}
	// Reserve space for tool failures, user-visible output and delivery.
	if len(r.nativeIDs) >= maxSpans/4 || len(r.data.Spans) >= maxSpans-128 {
		r.countSkippedNativeLocked()
		r.mu.Unlock()
		return
	}
	left, right := ms(start.Sub(r.data.StartedAt)), ms(end.Sub(r.data.StartedAt))
	if left < 0 || right < left {
		r.mu.Unlock()
		return
	}
	details := &SpanDetails{Label: name, Source: "codex_otel", Category: category, TraceID: trace, ParentSpanID: parent}
	raw, _ := json.Marshal(details)
	if r.detailBytes+len(raw) > 256<<10 {
		r.countSkippedNativeLocked()
		r.mu.Unlock()
		return
	}
	if r.nativeIDs == nil {
		r.nativeIDs = make(map[string]struct{})
	}
	r.nativeIDs[id] = struct{}{}
	r.detailBytes += len(raw)
	r.data.Spans = append(r.data.Spans, Span{ID: id, Name: "runtime.native", Owner: "runtime", StartMS: left, EndMS: &right, Status: "completed", Details: details})
	r.mu.Unlock()
	r.store.schedule(r)
}

func (r *Record) countSkippedNativeLocked() {
	r.data.Incomplete = true
	if r.data.Performance == nil {
		r.data.Performance = make(map[string]Metric)
	}
	const name = "runtime.native.skipped"
	m := r.data.Performance[name]
	m.Count++
	r.data.Performance[name] = m
}

// A native turn can be reused or restored from disk. Retain collisions and
// refuse ambiguous lookups, including late events for completed turns.
type nativeIdentity struct{ agent, session, turn string }

// RuntimeRef is the only writer and holds both s.mu and r.mu. Readers of just
// the identity can hold either lock.
func (r *Record) nativeKey() nativeIdentity {
	return nativeIdentity{r.data.AgentID, r.data.RuntimeSessionID, r.data.RuntimeTurnID}
}

func (s *Store) indexNativeLocked(r *Record, old nativeIdentity) {
	s.removeNativeLocked(r, old)
	k := r.nativeKey()
	if k.agent == "" || k.session == "" || k.turn == "" {
		return
	}
	if s.byNative == nil {
		s.byNative = make(map[nativeIdentity][]*Record)
	}
	s.byNative[k] = append(s.byNative[k], r)
}

func (s *Store) removeNativeLocked(r *Record, k nativeIdentity) {
	bucket := s.byNative[k]
	if i := slices.Index(bucket, r); i >= 0 {
		if len(bucket) == 1 {
			delete(s.byNative, k)
		} else {
			s.byNative[k] = slices.Delete(bucket, i, i+1)
		}
	}
}

func (s *Store) nativeLocked(key nativeIdentity, activeOnly bool) *Record {
	var found *Record
	for _, r := range s.byNative[key] {
		if activeOnly {
			r.mu.Lock()
			active := r.data.Status == "running"
			r.mu.Unlock()
			if !active {
				continue
			}
		}
		if found != nil {
			return nil
		}
		found = r
	}
	return found
}
