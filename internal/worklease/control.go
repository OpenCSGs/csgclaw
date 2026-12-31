package worklease

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	agentruntime "csgclaw/internal/runtime"
)

const ControlEventTypeParticipantWorkStopRequested = "participant.work.stop_requested"

type ControlEvent struct {
	RegistryEpoch string    `json:"registry_epoch"`
	ParticipantID string    `json:"participant_id"`
	RoomID        string    `json:"room_id"`
	ThreadRootID  string    `json:"thread_root_id,omitempty"`
	LeaseID       string    `json:"lease_id"`
	RequestID     string    `json:"request_id"`
	RequestedAt   time.Time `json:"requested_at"`
}

// ControlBus is a bounded, best-effort path for participant-directed runtime
// controls. The Registry remains the source of truth when a live event is lost.
type ControlBus struct {
	mu          sync.Mutex
	nextID      int
	subscribers map[string]map[int]chan ControlEvent
}

type registeredTurnController struct {
	id         uint64
	controller agentruntime.TurnController
}

// TurnControlDispatcher routes a participant turn to its runtime-specific
// controller. A fallback controller is used for runtimes
// whose control plane is the participant SSE connection.
type TurnControlDispatcher struct {
	mu          sync.RWMutex
	nextID      uint64
	controllers map[string]map[uint64]agentruntime.TurnController
	fallback    agentruntime.TurnController
}

func NewTurnControlDispatcher(fallback agentruntime.TurnController) *TurnControlDispatcher {
	return &TurnControlDispatcher{
		controllers: make(map[string]map[uint64]agentruntime.TurnController),
		fallback:    fallback,
	}
}

func (d *TurnControlDispatcher) RegisterTurnController(
	participantID string,
	controller agentruntime.TurnController,
) func() {
	participantID = strings.TrimSpace(participantID)
	if d == nil || participantID == "" || controller == nil {
		return func() {}
	}
	d.mu.Lock()
	d.nextID++
	registered := registeredTurnController{id: d.nextID, controller: controller}
	byID := d.controllers[participantID]
	if byID == nil {
		byID = make(map[uint64]agentruntime.TurnController)
		d.controllers[participantID] = byID
	}
	byID[registered.id] = registered.controller
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		if byID := d.controllers[participantID]; byID != nil {
			delete(byID, registered.id)
			if len(byID) == 0 {
				delete(d.controllers, participantID)
			}
		}
		d.mu.Unlock()
	}
}

func (d *TurnControlDispatcher) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	if d == nil {
		return agentruntime.ErrTurnControlUnavailable
	}
	participantID := strings.TrimSpace(ref.ParticipantID)
	d.mu.RLock()
	byID := d.controllers[participantID]
	registered := make([]registeredTurnController, 0, len(byID))
	for id, controller := range byID {
		registered = append(registered, registeredTurnController{id: id, controller: controller})
	}
	fallback := d.fallback
	d.mu.RUnlock()
	sort.Slice(registered, func(i, j int) bool { return registered[i].id > registered[j].id })
	for _, candidate := range registered {
		err := candidate.controller.StopTurn(ctx, ref)
		if errors.Is(err, agentruntime.ErrTurnNotFound) {
			continue
		}
		return err
	}
	if fallback == nil {
		if len(registered) > 0 {
			return agentruntime.ErrTurnNotFound
		}
		return agentruntime.ErrTurnControlUnavailable
	}
	return fallback.StopTurn(ctx, ref)
}

// turnRequestController lets a controller resolve the full turn ref for a
// room/request pair before the stop path knows a lease id. The built-in
// execution adapter keeps this controller registered even when lease
// registration or renewal failed, so "no lease" does not mean "no runtime".
// Returning the real ref keeps TurnController.StopTurn's exact lease check.
type turnRequestController interface {
	TurnRefForRequest(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool)
}

// HasTurnTarget reports whether a stop attempt has anywhere to go without
// mutating the lease first. It is used only for leases that did not advertise
// turn_stop_v1: a registered/reachable controller may still stop the turn,
// while a completely unreachable turn keeps the explicit 409 rejection.
func (d *TurnControlDispatcher) HasTurnTarget(participantID, roomID, requestID, threadRootID string) bool {
	if d == nil {
		return false
	}
	participantID = strings.TrimSpace(participantID)
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	threadRootID = strings.TrimSpace(threadRootID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	if participantID != "" {
		for _, controller := range d.controllers[participantID] {
			if resolver, ok := controller.(turnRequestController); ok {
				if _, matched := resolver.TurnRefForRequest(roomID, requestID, threadRootID); matched {
					return true
				}
				continue
			}
			// Controllers without a request resolver cannot be introspected;
			// allow the exact StopTurn attempt to decide.
			return true
		}
	} else {
		for _, byID := range d.controllers {
			for _, controller := range byID {
				if resolver, ok := controller.(turnRequestController); ok {
					if _, matched := resolver.TurnRefForRequest(roomID, requestID, threadRootID); matched {
						return true
					}
					continue
				}
				return true
			}
		}
	}
	if d.fallback == nil {
		return false
	}
	// ControlBus delivery is the legacy SSE control plane and is gated by the
	// lease's advertised capability. A subscriber alone is not proof that an
	// old runtime can stop a turn that never advertised turn_stop_v1.
	if _, ok := d.fallback.(*ControlBus); ok {
		return false
	}
	return true
}

// TurnParticipantsByRequest returns the participant IDs whose registered
// controller currently maps the request to a live turn. Request-scoped stop
// paths use it to apply the same goal-pause semantics as lease-scoped stops
// even when no active work lease record exists.
func (d *TurnControlDispatcher) TurnParticipantsByRequest(participantID, roomID, requestID, threadRootID string) []string {
	if d == nil {
		return nil
	}
	participantID = strings.TrimSpace(participantID)
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	threadRootID = strings.TrimSpace(threadRootID)
	d.mu.RLock()
	defer d.mu.RUnlock()
	var participantIDs []string
	if participantID != "" {
		participantIDs = append(participantIDs, participantID)
	} else {
		for id := range d.controllers {
			participantIDs = append(participantIDs, id)
		}
		sort.Strings(participantIDs)
	}
	seen := make(map[string]struct{})
	var matchedIDs []string
	for _, id := range participantIDs {
		for _, controller := range d.controllers[id] {
			resolver, ok := controller.(turnRequestController)
			if !ok {
				continue
			}
			ref, matched := resolver.TurnRefForRequest(roomID, requestID, threadRootID)
			if !matched {
				continue
			}
			resolved := strings.TrimSpace(ref.ParticipantID)
			if resolved == "" {
				resolved = id
			}
			if resolved == "" {
				continue
			}
			if _, ok := seen[resolved]; ok {
				continue
			}
			seen[resolved] = struct{}{}
			matchedIDs = append(matchedIDs, resolved)
		}
	}
	sort.Strings(matchedIDs)
	return matchedIDs
}

// StopTurnByRequest stops a live runtime turn whose work lease is missing.
// It returns true when a runtime controller accepted the stop, false when all
// registered controllers resolved the request and none owned it, and
// ErrTurnControlUnresolvable when a controller exists but cannot map a request
// to its current turn ref. Callers must not reconcile persisted progress to
// interrupted in the unresolvable case: lack of proof is not proof the turn
// stopped.
func (d *TurnControlDispatcher) StopTurnByRequest(ctx context.Context, participantID, roomID, requestID, threadRootID string) (bool, error) {
	if d == nil {
		return false, agentruntime.ErrTurnControlUnavailable
	}
	participantID = strings.TrimSpace(participantID)
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	threadRootID = strings.TrimSpace(threadRootID)
	d.mu.RLock()
	participantIDs := make([]string, 0, len(d.controllers))
	if participantID != "" {
		participantIDs = append(participantIDs, participantID)
	} else {
		for id := range d.controllers {
			participantIDs = append(participantIDs, id)
		}
		sort.Strings(participantIDs)
	}
	matches := make([]registeredTurnController, 0, 1)
	matchResolvers := make([]turnRequestController, 0, 1)
	matchRefs := make([]agentruntime.TurnRef, 0, 1)
	unresolvable := false
	for _, id := range participantIDs {
		byID := d.controllers[id]
		ids := make([]uint64, 0, len(byID))
		for controllerID := range byID {
			ids = append(ids, controllerID)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
		for _, controllerID := range ids {
			controller := byID[controllerID]
			resolver, ok := controller.(turnRequestController)
			if !ok {
				unresolvable = true
				continue
			}
			ref, matched := resolver.TurnRefForRequest(roomID, requestID, threadRootID)
			if !matched {
				continue
			}
			if len(matches) > 0 {
				d.mu.RUnlock()
				return false, ErrConflict
			}
			matches = append(matches, registeredTurnController{id: controllerID, controller: controller})
			matchResolvers = append(matchResolvers, resolver)
			matchRefs = append(matchRefs, ref)
		}
	}
	fallback := d.fallback
	d.mu.RUnlock()
	if len(matches) > 0 {
		controller := matches[0].controller
		resolver := matchResolvers[0]
		ref := matchRefs[0]
		for attempt := 0; attempt < 2; attempt++ {
			err := controller.StopTurn(ctx, ref)
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, agentruntime.ErrTurnNotFound) {
				return false, err
			}
			// The turn can rotate its lease between resolution and stop; resolve
			// once more and retry. If it still cannot be found the controller
			// finished or rotated away, so it no longer owns a stoppable ref.
			nextRef, matched := resolver.TurnRefForRequest(roomID, requestID, threadRootID)
			if !matched || nextRef.LeaseID == ref.LeaseID {
				return false, nil
			}
			ref = nextRef
		}
		return false, nil
	}
	if participantID != "" && fallback != nil {
		ref := agentruntime.TurnRef{ParticipantID: participantID, RoomID: roomID, ThreadRootID: threadRootID, RequestID: requestID}
		err := fallback.StopTurn(ctx, ref)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, agentruntime.ErrTurnControlUnavailable) && !errors.Is(err, agentruntime.ErrTurnNotFound) {
			return false, err
		}
	}
	if unresolvable {
		return false, ErrTurnControlUnresolvable
	}
	return false, nil
}

func NewControlBus() *ControlBus {
	return &ControlBus{subscribers: make(map[string]map[int]chan ControlEvent)}
}

func (b *ControlBus) Subscribe(participantID string) (<-chan ControlEvent, func()) {
	ch := make(chan ControlEvent, 16)
	participantID = strings.TrimSpace(participantID)
	if b == nil || participantID == "" {
		close(ch)
		return ch, func() {}
	}

	b.mu.Lock()
	id := b.nextID
	b.nextID++
	byID := b.subscribers[participantID]
	if byID == nil {
		byID = make(map[int]chan ControlEvent)
		b.subscribers[participantID] = byID
	}
	byID[id] = ch
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		if byID := b.subscribers[participantID]; byID != nil {
			delete(byID, id)
			if len(byID) == 0 {
				delete(b.subscribers, participantID)
			}
		}
		b.mu.Unlock()
	}
}

func (b *ControlBus) HasSubscribers(participantID string) bool {
	if b == nil {
		return false
	}
	participantID = strings.TrimSpace(participantID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if participantID == "" {
		for _, byID := range b.subscribers {
			if len(byID) > 0 {
				return true
			}
		}
		return false
	}
	return len(b.subscribers[participantID]) > 0
}

func (b *ControlBus) Publish(event ControlEvent) {
	if b == nil {
		return
	}
	b.mu.Lock()
	targets := make([]chan ControlEvent, 0, len(b.subscribers[event.ParticipantID]))
	for _, subscriber := range b.subscribers[event.ParticipantID] {
		targets = append(targets, subscriber)
	}
	b.mu.Unlock()

	for _, subscriber := range targets {
		select {
		case subscriber <- event:
		default:
		}
	}
}

func (b *ControlBus) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	if b == nil {
		return agentruntime.ErrTurnControlUnavailable
	}
	event := ControlEvent{
		RegistryEpoch: strings.TrimSpace(ref.RegistryEpoch),
		ParticipantID: strings.TrimSpace(ref.ParticipantID),
		RoomID:        strings.TrimSpace(ref.RoomID),
		ThreadRootID:  strings.TrimSpace(ref.ThreadRootID),
		LeaseID:       strings.TrimSpace(ref.LeaseID),
		RequestID:     strings.TrimSpace(ref.RequestID),
		RequestedAt:   ref.RequestedAt.UTC(),
	}
	if event.RequestedAt.IsZero() {
		event.RequestedAt = time.Now().UTC()
	}
	b.mu.Lock()
	targets := make([]chan ControlEvent, 0, len(b.subscribers[event.ParticipantID]))
	for _, subscriber := range b.subscribers[event.ParticipantID] {
		targets = append(targets, subscriber)
	}
	b.mu.Unlock()

	delivered := false
	for _, subscriber := range targets {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case subscriber <- event:
			delivered = true
		default:
		}
	}
	if !delivered {
		return agentruntime.ErrTurnControlUnavailable
	}
	return nil
}
