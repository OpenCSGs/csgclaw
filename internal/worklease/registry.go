package worklease

import (
	"context"
	"csgclaw/internal/modelcap"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
)

const (
	DefaultTTLSeconds = 15
	MinTTLSeconds     = 5
	MaxTTLSeconds     = 60
	// TombstoneTTL bounds how long a finished lease rejects late writes.
	TombstoneTTL = 70 * time.Second
	// ExpiredLeaseRetention is the grace period for restoring the exact same
	// lease across transient renewal failures. Once it lapses, Renew returns
	// ErrLeaseNotFound and the runtime rotates to a fresh lease ID; the expired
	// record becomes a lightweight retired tombstone so legacy StartOrRenew
	// cannot recreate the same lease ID at revision 1.
	ExpiredLeaseRetention = 2 * TombstoneTTL
	// RetiredLeaseRetention bounds how long a retired lease tombstone stays in
	// the registry when nobody ever sends Finish for it (for example after a
	// runtime crashed or rotated to a fresh lease ID). During this window a
	// legacy StartOrRenew for the old ID gets ErrClosed instead of recreating it
	// at revision 1. Retired tombstones are lightweight: status, capabilities,
	// and stop payload are dropped when the lease retires.
	RetiredLeaseRetention = 24 * time.Hour
	// ForgottenLeaseRetention bounds the compact key-only memory of IDs whose
	// full tombstone was already pruned. It keeps late legacy PUTs from
	// resurrecting an old ID without growing the registry forever in a
	// long-running server. After this window reusing the exact old UUID is
	// equivalent to a server restart; realistic late retries arrive earlier.
	ForgottenLeaseRetention = 24 * time.Hour
	forgottenSweepInterval  = time.Minute
	JanitorInterval         = time.Second
	MaxThinkingBytes        = 16 * 1024
	StatusRateWindow        = time.Second
	MaxStatusPerWindow      = 10

	// retiredStopVerifyConcurrency bounds background controller verification for
	// retired leases with unresolved stop intent; retiredStopVerifyTimeout bounds
	// each controller call without blocking the API request or janitor sweep.
	retiredStopVerifyConcurrency = 4
	retiredStopVerifyTimeout     = 10 * time.Second
)

var (
	ErrParticipantNotFound     = errors.New("participant not found")
	ErrRoomNotFound            = errors.New("room not found")
	ErrNotRoomMember           = errors.New("participant is not a room member")
	ErrConflict                = errors.New("work lease metadata conflicts with the active lease")
	ErrClosed                  = errors.New("work lease is closed")
	ErrLeaseForgotten          = errors.New("work lease was closed and forgotten")
	ErrLeaseNotFound           = errors.New("active work lease not found")
	ErrInvalidStatus           = errors.New("invalid work lease status")
	ErrRateLimited             = errors.New("work lease status update rate limit exceeded")
	ErrTurnControlFailed       = errors.New("turn stop delivery failed")
	ErrTurnControlTimedOut     = errors.New("turn stop delivery timed out")
	ErrTurnControlUnresolvable = errors.New("turn controller cannot resolve stop request")
	ErrUnavailable             = errors.New("work lease service is not configured")
)

type ParticipantWorkLease struct {
	ParticipantID string
	LeaseID       string
	RoomID        string
	ThreadRootID  string
	RequestID     string
	TaskID        string
	TaskAttempt   int
	Kind          string
	Capabilities  []string
	TTLSeconds    int
	TTLExplicit   bool
}

type ParticipantWorkReporter interface {
	StartOrRenew(ctx context.Context, lease ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error)
	Stop(ctx context.Context, participantID, leaseID string) error
}

// ParticipantWorkRenewer separates renewal from creation. A renewal must never
// create a fresh revision-1 lease for an ID that has already been forgotten;
// callers that receive ErrLeaseNotFound rotate to a new lease ID instead.
type ParticipantWorkRenewer interface {
	Renew(ctx context.Context, lease ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error)
}

// RenewLease uses the explicit renewal contract when the reporter supports it.
// Reporters without Renew keep the legacy StartOrRenew behavior (test fakes and
// older in-process adapters).
func RenewLease(ctx context.Context, reporter ParticipantWorkReporter, lease ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	if renewer, ok := reporter.(ParticipantWorkRenewer); ok {
		return renewer.Renew(ctx, lease)
	}
	return reporter.StartOrRenew(ctx, lease)
}

type ParticipantWorkStatusReporter interface {
	UpdateStatus(ctx context.Context, participantID, leaseID string, request apitypes.ParticipantWorkStatusPatchRequest) (apitypes.ParticipantWorkUpdate, bool, error)
}

type ParticipantWorkFinisher interface {
	Finish(ctx context.Context, participantID, leaseID, outcome string) error
}

type ParticipantWorkController interface {
	ParticipantWorkReporter
	UpdateStatus(ctx context.Context, participantID, leaseID string, request apitypes.ParticipantWorkStatusPatchRequest) (apitypes.ParticipantWorkUpdate, bool, error)
	RequestStop(ctx context.Context, participantID string, request apitypes.ParticipantWorkStopRequest) (apitypes.ParticipantWorkStopResponse, error)
}

type ParticipantDirectory interface {
	Get(channel, id string) (apitypes.Participant, bool)
}

type IMService interface {
	RecordContextUsage(roomID, userID string, usage modelcap.ContextUsage) (uint64, error)
	ResolveUserID(userID string) string
	Room(roomID string) (im.Room, bool)
	User(userID string) (im.User, bool)
	DeliverMessage(req im.DeliverMessageRequest) (im.Message, error)
}

// Expiry is a view-layer liveness signal, not proof that the runtime exited:
// a sleeping machine or a delayed renewal can outlive the lease while the
// runtime still owns the turn. Never derive turn status from expiry here; the
// explicit stop endpoint reconciles persisted progress when the user asks to
// stop a turn whose lease is already gone.

type Option func(*Registry)

func WithClock(now func() time.Time) Option {
	return func(registry *Registry) {
		if now != nil {
			registry.now = now
		}
	}
}

func WithEpoch(epoch string) Option {
	return func(registry *Registry) {
		if epoch = strings.TrimSpace(epoch); epoch != "" {
			registry.epoch = epoch
		}
	}
}

type leaseKey struct {
	participantID string
	leaseID       string
}

type activeLease struct {
	done                  chan struct{}
	participantID         string
	leaseID               string
	userID                string
	roomID                string
	threadRootID          string
	requestID             string
	taskID                string
	taskAttempt           int
	kind                  string
	revision              uint64
	expiresAt             time.Time
	capabilities          []string
	status                *apitypes.ParticipantWorkStatus
	statusSequence        uint64
	stopRequestedAt       *time.Time
	stopState             string
	stopError             string
	statusWindowStartedAt time.Time
	statusWindowCount     int
}

type leaseState string

const (
	leaseStateActive  leaseState = "active"
	leaseStateExpired leaseState = "expired"
	leaseStateRetired leaseState = "retired"
	leaseStateClosed  leaseState = "closed"
)

// leaseRecord is the single owner of a lease ID's lifecycle. Active, expired,
// retired, and closed states share the same record and revision history:
//
//   - active  -> expired: Sweep stops advertising it, emits idle(expired), and
//     keeps its capabilities/status/stop state for a bounded grace period so a
//     transient renewal outage can restore the exact same lease with rev+1.
//   - expired -> active: Renew restores the record while it is still retained;
//     legacy StartOrRenew (without explicit renew) restores it as well, even if
//     the renewal arrives just before the janitor retires the record.
//   - expired -> retired: after ExpiredLeaseRetention the payload is dropped,
//     and a lightweight tombstone keeps the ID from being recreated at
//     revision 1 for RetiredLeaseRetention. Updated runtimes renew explicitly
//     and rotate on 404; legacy StartOrRenew gets ErrClosed and stops retrying.
//     Finish records the terminal release and clears it after TombstoneTTL;
//     abandoned tombstones are swept after RetiredLeaseRetention.
//   - active/expired -> closed: Finish records the terminal outcome and blocks
//     late writes until the tombstone window expires.
type leaseRecord struct {
	state       leaseState
	lease       activeLease
	expiredAt   time.Time
	retiredAt   time.Time
	rejectUntil time.Time
	outcome     string
}

// retireLocked drops the status/capability payload of an expired lease while
// keeping its key so a legacy renewal without the renew field cannot revive
// it as a fresh revision-1 lease before the retired tombstone is swept.
type retiredStopNotice struct {
	update apitypes.ParticipantWorkUpdate
	lease  activeLease
}

func (r *Registry) forgetLocked(key leaseKey, now time.Time) {
	if r.forgotten == nil {
		r.forgotten = make(map[leaseKey]time.Time)
	}
	r.forgotten[key] = now.UTC()
}

func (r *Registry) retireLocked(key leaseKey, record *leaseRecord, now time.Time) *retiredStopNotice {
	if record == nil {
		return nil
	}
	var notice *retiredStopNotice
	lease := record.lease
	if lease.stopRequestedAt != nil && lease.stopState != apitypes.ParticipantWorkStopStateStopped {
		// A stop intent cannot evaporate when the expiration grace ends, but a
		// missing lease does not prove the runtime stopped. Emit the lease timeout
		// state honestly; finishRetiredStop asks the live controller before any
		// persisted progress snapshot is reconciled to interrupted.
		lease.revision++
		lease.stopState = apitypes.ParticipantWorkStopStateTimedOut
		lease.stopError = "runtime did not confirm turn stop before the lease was retired"
		update := r.updateFor(lease, apitypes.ParticipantWorkStateIdle, apitypes.ParticipantWorkReasonStopTimedOut)
		record.outcome = apitypes.ParticipantWorkOutcomeStopTimedOut
		notice = &retiredStopNotice{update: update, lease: lease}
	}
	record.state = leaseStateRetired
	record.expiredAt = time.Time{}
	record.retiredAt = now.UTC()
	record.rejectUntil = time.Time{}
	if notice == nil {
		record.outcome = ""
	}
	record.lease = activeLease{participantID: key.participantID, leaseID: key.leaseID}
	return notice
}

func (r *Registry) finishRetiredStop(notice *retiredStopNotice) {
	if r == nil || notice == nil {
		return
	}
	r.publish(notice.update)
	// Controller verification can wait on a runtime's stop path; never hold the
	// renewal request, Sweep caller or registry lock behind it. Bound concurrent
	// verifications so a burst of retired stop intents stays contained.
	r.retireWG.Add(1)
	lease := notice.lease
	go func() {
		defer r.retireWG.Done()
		// Verification calls external controllers and IM services. A panic in
		// either must not crash the whole process from this background
		// goroutine; treat it like an unverifiable controller and leave the
		// persisted progress runtime-owned (never write interrupted).
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("retired stop verification panicked; leaving persisted progress runtime-owned",
					"participant_id", lease.participantID,
					"room_id", lease.roomID,
					"request_id", lease.requestID,
					"lease_id", lease.leaseID,
					"panic", recovered,
				)
			}
		}()
		if r.retireSlots != nil {
			// Bound both active verification and queue wait. A saturated queue
			// times out as unverifiable rather than delaying behind N waves of
			// 10-second controller calls.
			timer := time.NewTimer(r.retireQueueWaitTimeout())
			defer timer.Stop()
			select {
			case r.retireSlots <- struct{}{}:
				defer func() { <-r.retireSlots }()
			case <-timer.C:
				slog.Warn("retired stop verification skipped: queue wait timed out",
					"participant_id", lease.participantID,
					"room_id", lease.roomID,
					"request_id", lease.requestID,
					"lease_id", lease.leaseID,
				)
				return
			}
		}
		r.verifyRetiredStop(lease)
	}()
}

func (r *Registry) retireQueueWaitTimeout() time.Duration {
	if r != nil && r.retireQueueTimeout > 0 {
		return r.retireQueueTimeout
	}
	return retiredStopVerifyTimeout
}

func (r *Registry) waitRetiredStops() {
	if r != nil {
		r.retireWG.Wait()
	}
}

func (r *Registry) verifyRetiredStop(lease activeLease) {
	// A retired lease only proves the runtime stopped renewing it. Ask a live
	// controller to stop the actual turn before touching persisted progress:
	// an accepted stop or an unverifiable controller leaves progress to the
	// runtime's own terminal snapshot, while an explicit no-owner answer proves
	// there is no live turn left to wait for. A nil dispatcher is unverifiable,
	// not proof of ownership, and returns ErrTurnControlUnavailable here.
	stopCtx, cancel := context.WithTimeout(context.Background(), retiredStopVerifyTimeout)
	accepted, err := r.turnControls.StopTurnByRequest(
		stopCtx,
		lease.participantID,
		lease.roomID,
		lease.requestID,
		lease.threadRootID,
	)
	cancel()
	if accepted || err != nil {
		return
	}
	interruptor, ok := r.im.(interface {
		InterruptTurnProgress(roomID, requestID, threadRootID, senderID string) (bool, error)
	})
	if !ok {
		return
	}
	changed, _ := interruptor.InterruptTurnProgress(lease.roomID, lease.requestID, lease.threadRootID, lease.userID)
	if changed || lease.threadRootID != "" {
		return
	}
	if topics, ok := r.im.(interface {
		ScionReplyTopic(roomID, sourceMessageID string) string
	}); ok {
		if topic := strings.TrimSpace(topics.ScionReplyTopic(lease.roomID, lease.requestID)); topic != "" {
			_, _ = interruptor.InterruptTurnProgress(lease.roomID, lease.requestID, topic, lease.userID)
		}
	}
}

type Registry struct {
	participants ParticipantDirectory
	im           IMService
	bus          *Bus
	controlBus   *ControlBus
	turnControls *TurnControlDispatcher
	epoch        string
	now          func() time.Time

	mu                 sync.Mutex
	records            map[leaseKey]*leaseRecord
	forgotten          map[leaseKey]time.Time
	forgottenSweptAt   time.Time
	activeBySubject    map[string]map[string]map[string]struct{}
	retireSlots        chan struct{}
	retireQueueTimeout time.Duration
	retireWG           sync.WaitGroup
}

func NewRegistry(participants ParticipantDirectory, imService IMService, bus *Bus, opts ...Option) *Registry {
	registry := &Registry{
		participants:       participants,
		im:                 imService,
		bus:                bus,
		epoch:              NewID(),
		now:                time.Now,
		records:            make(map[leaseKey]*leaseRecord),
		forgotten:          make(map[leaseKey]time.Time),
		activeBySubject:    make(map[string]map[string]map[string]struct{}),
		retireSlots:        make(chan struct{}, retiredStopVerifyConcurrency),
		retireQueueTimeout: retiredStopVerifyTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(registry)
		}
	}
	if registry.turnControls == nil && registry.controlBus != nil {
		registry.turnControls = NewTurnControlDispatcher(registry.controlBus)
	}
	return registry
}

func WithControlBus(bus *ControlBus) Option {
	return func(registry *Registry) {
		registry.controlBus = bus
	}
}

func WithTurnControlDispatcher(dispatcher *TurnControlDispatcher) Option {
	return func(registry *Registry) {
		registry.turnControls = dispatcher
	}
}

func (r *Registry) RegisterTurnController(participantID string, controller agentruntime.TurnController) func() {
	if r == nil || r.turnControls == nil {
		return func() {}
	}
	return r.turnControls.RegisterTurnController(r.canonicalParticipantID(participantID), controller)
}

// ParticipantWorkRequestStopper is implemented by registries that can reach a
// live runtime turn by room/request/thread even when its work lease is gone.
type ParticipantWorkRequestStopper interface {
	StopTurnByRequest(ctx context.Context, participantID, roomID, requestID, threadRootID string) (bool, error)
}

// ParticipantWorkRequestParticipants resolves the live runtime participants
// for a request-scoped stop so callers can pause dependent room-task goals
// before signaling the controller.
type ParticipantWorkRequestParticipants interface {
	TurnParticipantsByRequest(participantID, roomID, requestID, threadRootID string) []string
}

// TurnParticipantsByRequest resolves live runtime participants for a
// request-scoped stop without requiring an active lease record.
func (r *Registry) TurnParticipantsByRequest(participantID, roomID, requestID, threadRootID string) []string {
	if r == nil || r.turnControls == nil {
		return nil
	}
	participantID = strings.TrimSpace(participantID)
	if participantID != "" {
		participantID = r.canonicalParticipantID(participantID)
	}
	return r.turnControls.TurnParticipantsByRequest(
		participantID, strings.TrimSpace(roomID), strings.TrimSpace(requestID), strings.TrimSpace(threadRootID),
	)
}

// HasTurnTargetByRequest reports whether a request-scoped stop can reach a
// registered runtime controller for the given participant/room/request/thread.
// It intentionally ignores legacy ControlBus subscribers, which are gated by
// the lease capability advertisement instead.
func (r *Registry) HasTurnTargetByRequest(participantID, roomID, requestID, threadRootID string) bool {
	if r == nil || r.turnControls == nil {
		return false
	}
	participantID = strings.TrimSpace(participantID)
	if participantID != "" {
		participantID = r.canonicalParticipantID(participantID)
	}
	return r.turnControls.HasTurnTarget(participantID, roomID, requestID, threadRootID)
}

// StopTurnByRequest asks a still-running runtime turn to stop even when its
// work lease is no longer active. It returns true only when a live controller
// accepted the stop signal; callers must not publish a terminal progress
// status while that turn is still executing. Active and expired lease records
// keep the stop intent on the record itself so a later renew/finish cannot
// lose it; only when no lifecycle record exists does it delegate to registered
// controllers by request.
func (r *Registry) StopTurnByRequest(ctx context.Context, participantID, roomID, requestID, threadRootID string) (bool, error) {
	if r == nil {
		return false, agentruntime.ErrTurnControlUnavailable
	}
	participantID = strings.TrimSpace(participantID)
	if participantID != "" {
		participantID = r.canonicalParticipantID(participantID)
	}
	roomID = strings.TrimSpace(roomID)
	requestID = strings.TrimSpace(requestID)
	threadRootID = strings.TrimSpace(threadRootID)
	for attempt := 0; attempt < 2; attempt++ {
		r.mu.Lock()
		var matchedKey leaseKey
		var matched *leaseRecord
		matches := 0
		for key, record := range r.records {
			if participantID != "" && key.participantID != participantID {
				continue
			}
			if record == nil || (record.state != leaseStateActive && record.state != leaseStateExpired) {
				continue
			}
			if record.lease.roomID != roomID || record.lease.requestID != requestID ||
				record.lease.threadRootID != threadRootID {
				continue
			}
			matches++
			matchedKey = key
			matched = record
		}
		if matches > 1 {
			r.mu.Unlock()
			return false, ErrConflict
		}
		if matched == nil {
			r.mu.Unlock()
			break
		}
		lease := matched.lease
		advertisedStop := slices.Contains(lease.capabilities, apitypes.ParticipantWorkCapabilityTurnStopV1)
		if !advertisedStop && (r.turnControls == nil ||
			!r.turnControls.HasTurnTarget(lease.participantID, lease.roomID, lease.requestID, lease.threadRootID)) {
			r.mu.Unlock()
			return false, ErrConflict
		}
		if matched.state == leaseStateActive {
			r.mu.Unlock()
			_, err := r.RequestStop(ctx, matchedKey.participantID, apitypes.ParticipantWorkStopRequest{
				LeaseID:   lease.leaseID,
				RoomID:    lease.roomID,
				RequestID: lease.requestID,
			})
			if errors.Is(err, ErrLeaseNotFound) || errors.Is(err, ErrClosed) {
				// The record left the active state after the lookup. Re-read it
				// once so an expired record can still keep the stop intent and
				// reach its controller.
				continue
			}
			if err != nil {
				return false, err
			}
			return true, nil
		}

		now := r.now().UTC()
		requestedAt := now
		if lease.stopRequestedAt != nil &&
			lease.stopState != apitypes.ParticipantWorkStopStateFailed &&
			lease.stopState != apitypes.ParticipantWorkStopStateTimedOut {
			requestedAt = *lease.stopRequestedAt
		} else {
			lease.stopRequestedAt = &requestedAt
			lease.stopState = apitypes.ParticipantWorkStopStateRequested
			lease.stopError = ""
			lease.revision++
			matched.lease = lease
		}
		ref := agentruntime.TurnRef{
			RegistryEpoch: r.epoch,
			ParticipantID: lease.participantID,
			RoomID:        lease.roomID,
			ThreadRootID:  lease.threadRootID,
			LeaseID:       lease.leaseID,
			RequestID:     lease.requestID,
			RequestedAt:   requestedAt,
		}
		r.mu.Unlock()

		if r.turnControls == nil {
			return false, nil
		}
		err := r.turnControls.StopTurn(ctx, ref)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, agentruntime.ErrTurnNotFound) || errors.Is(err, agentruntime.ErrTurnControlUnavailable) {
			accepted, fallbackErr := r.turnControls.StopTurnByRequest(ctx, participantID, roomID, requestID, lease.threadRootID)
			if fallbackErr != nil {
				return false, fallbackErr
			}
			if accepted {
				return true, nil
			}
			if !advertisedStop {
				return false, ErrConflict
			}
			return false, r.recordTurnControlFailure(matchedKey, requestedAt, err)
		}
		return false, r.recordTurnControlFailure(matchedKey, requestedAt, err)
	}
	if r.turnControls == nil {
		return false, nil
	}
	return r.turnControls.StopTurnByRequest(ctx, participantID, roomID, requestID, threadRootID)
}

func (r *Registry) Epoch() string {
	if r == nil {
		return ""
	}
	return r.epoch
}

func (r *Registry) StartOrRenew(ctx context.Context, request ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	return r.startOrRenew(ctx, request, false)
}

// Renew only extends or restores a lease that still has a lifecycle record.
// After the expired grace window or a terminal Finish, the lease ID is gone
// for good: reviving it would reset the revision and drop turn state.
func (r *Registry) Renew(ctx context.Context, request ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	return r.startOrRenew(ctx, request, true)
}

func (r *Registry) startOrRenew(_ context.Context, request ParticipantWorkLease, renewOnly bool) (apitypes.ParticipantWorkUpdate, error) {
	if r == nil || r.participants == nil || r.im == nil {
		return apitypes.ParticipantWorkUpdate{}, ErrUnavailable
	}
	normalized, err := r.validate(request)
	if err != nil {
		return apitypes.ParticipantWorkUpdate{}, err
	}
	now := r.now().UTC()
	key := leaseKey{participantID: normalized.participantID, leaseID: normalized.leaseID}

	r.mu.Lock()
	record := r.records[key]
	if renewOnly && record != nil && record.state == leaseStateExpired &&
		!record.expiredAt.IsZero() && now.Sub(record.expiredAt) >= ExpiredLeaseRetention {
		// Explicit renewal never restores a lease past the grace window. The
		// caller rotates to a fresh ID; any unresolved stop intent is finalized
		// by the retirement notice instead of being silently dropped.
		notice := r.retireLocked(key, record, now)
		r.mu.Unlock()
		r.finishRetiredStop(notice)
		return apitypes.ParticipantWorkUpdate{}, ErrLeaseNotFound
	}
	reason := apitypes.ParticipantWorkReasonStarted
	var lease activeLease
	if record == nil {
		if renewOnly {
			r.mu.Unlock()
			return apitypes.ParticipantWorkUpdate{}, ErrLeaseNotFound
		}
		if _, forgotten := r.forgotten[key]; forgotten {
			// Terminal records are compacted into this process-lifetime guard
			// when their retention window expires. Remembering the key lets a
			// legacy client create a brand-new lease ID while still refusing to
			// resurrect an old closed/retired ID at revision 1. This is a
			// distinct condition from a remembered closed/retired record so
			// callers can tell "rotate the lease ID" from "the ID is closed".
			r.mu.Unlock()
			return apitypes.ParticipantWorkUpdate{}, ErrLeaseForgotten
		}
		lease = normalized
		lease.done = make(chan struct{})
		lease.revision = 1
		record = &leaseRecord{state: leaseStateActive, lease: lease}
		r.records[key] = record
		r.addSubjectLocked(lease.roomID, lease.participantID, key.leaseID)
	} else {
		switch record.state {
		case leaseStateClosed:
			r.mu.Unlock()
			return apitypes.ParticipantWorkUpdate{}, ErrClosed
		case leaseStateRetired:
			r.mu.Unlock()
			if renewOnly {
				return apitypes.ParticipantWorkUpdate{}, ErrLeaseNotFound
			}
			return apitypes.ParticipantWorkUpdate{}, ErrClosed
		case leaseStateActive, leaseStateExpired:
			if !sameMetadata(record.lease, normalized) {
				r.mu.Unlock()
				return apitypes.ParticipantWorkUpdate{}, ErrConflict
			}
			capabilities, ok := mergeCapabilities(record.lease.capabilities, normalized.capabilities)
			if !ok {
				r.mu.Unlock()
				return apitypes.ParticipantWorkUpdate{}, ErrConflict
			}
			lease = record.lease
			if record.state == leaseStateExpired {
				// Expiry only removed the lease from the active view; restoring it
				// keeps the full state and advances the revision. Legacy clients
				// that renew without the renew field still recover here until the
				// janitor retires the record; after that they get ErrClosed
				// instead of a fresh revision-1 lease.
				lease.done = make(chan struct{})
				r.addSubjectLocked(lease.roomID, lease.participantID, key.leaseID)
				record.expiredAt = time.Time{}
			}
			lease.revision++
			lease.capabilities = capabilities
			record.state = leaseStateActive
			reason = apitypes.ParticipantWorkReasonRenewed
		default:
			r.mu.Unlock()
			return apitypes.ParticipantWorkUpdate{}, ErrUnavailable
		}
	}
	lease.expiresAt = now.Add(time.Duration(clampTTL(request.TTLSeconds, request.TTLExplicit)) * time.Second)
	record.lease = lease
	update := r.updateFor(lease, apitypes.ParticipantWorkStateWorking, reason)
	r.mu.Unlock()

	r.publish(update)
	return update, nil
}

func (r *Registry) UpdateStatus(
	_ context.Context,
	participantID,
	leaseID string,
	request apitypes.ParticipantWorkStatusPatchRequest,
) (apitypes.ParticipantWorkUpdate, bool, error) {
	if r == nil {
		return apitypes.ParticipantWorkUpdate{}, false, ErrUnavailable
	}
	participantID = r.canonicalParticipantID(participantID)
	leaseID = strings.TrimSpace(leaseID)
	if err := validateStatusPatch(request); err != nil {
		return apitypes.ParticipantWorkUpdate{}, false, err
	}
	key := leaseKey{participantID: participantID, leaseID: leaseID}
	now := r.now().UTC()

	r.mu.Lock()
	record := r.records[key]
	if record == nil || record.state != leaseStateActive {
		r.mu.Unlock()
		if record != nil && record.state == leaseStateClosed {
			return apitypes.ParticipantWorkUpdate{}, false, ErrClosed
		}
		return apitypes.ParticipantWorkUpdate{}, false, ErrLeaseNotFound
	}
	lease := record.lease
	if lease.stopState == apitypes.ParticipantWorkStopStateRequested {
		update := r.updateFor(lease, apitypes.ParticipantWorkStateWorking, apitypes.ParticipantWorkReasonStopRequested)
		r.mu.Unlock()
		return update, true, nil
	}
	if request.Sequence <= lease.statusSequence {
		r.mu.Unlock()
		return apitypes.ParticipantWorkUpdate{}, false, nil
	}
	if !capabilitiesExtend(lease.capabilities, request.Capabilities) {
		r.mu.Unlock()
		return apitypes.ParticipantWorkUpdate{}, false, ErrConflict
	}
	if lease.statusWindowStartedAt.IsZero() || now.Sub(lease.statusWindowStartedAt) >= StatusRateWindow {
		lease.statusWindowStartedAt = now
		lease.statusWindowCount = 0
	}
	// A clear can exceed the quota once. It consumes the published sample,
	// so subsequent updates are still rate limited.
	clearsOutputRate := lease.status != nil && lease.status.OutputTokensPerSecond > 0 &&
		request.OutputTokensPerSecond == 0
	if lease.statusWindowCount >= MaxStatusPerWindow && !clearsOutputRate {
		r.mu.Unlock()
		return apitypes.ParticipantWorkUpdate{}, false, ErrRateLimited
	}
	var usageEpoch uint64
	if lease.status != nil {
		usageEpoch = lease.status.ContextUsageEpoch
	}
	if request.ContextUsage != nil && lease.threadRootID == "" {
		usage := modelcap.CloneUsage(request.ContextUsage)
		if usage.UpdatedAt == "" {
			usage.UpdatedAt = now.Format(time.RFC3339Nano)
		}
		epoch, err := r.im.RecordContextUsage(lease.roomID, lease.userID, *usage)
		if err != nil {
			r.mu.Unlock()
			return apitypes.ParticipantWorkUpdate{}, false, err
		}
		request.ContextUsage = usage
		usageEpoch = epoch
	}
	lease.statusWindowCount++
	lease.capabilities = append([]string(nil), request.Capabilities...)
	lease.statusSequence = request.Sequence
	if request.ContextUsage == nil && lease.status != nil {
		request.ContextUsage = lease.status.ContextUsage
	}
	lease.status = &apitypes.ParticipantWorkStatus{
		ContextUsageEpoch:     usageEpoch,
		OutputTokensPerSecond: request.OutputTokensPerSecond,
		OutputRateSampledAt:   request.OutputRateSampledAt,
		ContextUsage:          modelcap.CloneUsage(request.ContextUsage),
		Sequence:              request.Sequence,
		Phase:                 request.Phase,
		Stage:                 request.Stage,
		Thinking:              cloneThinking(request.Thinking),
	}
	lease.revision++
	record.lease = lease
	update := r.updateFor(lease, apitypes.ParticipantWorkStateWorking, apitypes.ParticipantWorkReasonStatusUpdated)
	r.mu.Unlock()

	r.publish(update)
	return update, true, nil
}

func (r *Registry) RequestStop(
	ctx context.Context,
	participantID string,
	request apitypes.ParticipantWorkStopRequest,
) (apitypes.ParticipantWorkStopResponse, error) {
	if r == nil || r.participants == nil || r.im == nil {
		return apitypes.ParticipantWorkStopResponse{}, ErrUnavailable
	}
	normalized, err := r.validate(ParticipantWorkLease{
		ParticipantID: participantID,
		LeaseID:       request.LeaseID,
		RoomID:        request.RoomID,
		RequestID:     request.RequestID,
		Kind:          apitypes.ParticipantWorkKindAgentTurn,
	})
	if err != nil {
		return apitypes.ParticipantWorkStopResponse{}, err
	}
	key := leaseKey{participantID: normalized.participantID, leaseID: strings.TrimSpace(request.LeaseID)}
	now := r.now().UTC()

	var workUpdate *apitypes.ParticipantWorkUpdate
	r.mu.Lock()
	record := r.records[key]
	if record == nil || record.state != leaseStateActive {
		r.mu.Unlock()
		if record != nil && record.state == leaseStateClosed {
			return apitypes.ParticipantWorkStopResponse{}, ErrClosed
		}
		return apitypes.ParticipantWorkStopResponse{}, ErrLeaseNotFound
	}
	lease := record.lease
	if lease.roomID != normalized.roomID || lease.requestID != normalized.requestID {
		r.mu.Unlock()
		return apitypes.ParticipantWorkStopResponse{}, ErrConflict
	}
	advertisedStop := slices.Contains(lease.capabilities, apitypes.ParticipantWorkCapabilityTurnStopV1)
	if !advertisedStop && (r.turnControls == nil ||
		!r.turnControls.HasTurnTarget(lease.participantID, lease.roomID, lease.requestID, lease.threadRootID)) {
		r.mu.Unlock()
		return apitypes.ParticipantWorkStopResponse{}, ErrConflict
	}
	if lease.stopRequestedAt == nil ||
		lease.stopState == apitypes.ParticipantWorkStopStateFailed ||
		lease.stopState == apitypes.ParticipantWorkStopStateTimedOut {
		requestedAt := now
		lease.stopRequestedAt = &requestedAt
		lease.stopState = apitypes.ParticipantWorkStopStateRequested
		lease.stopError = ""
		lease.revision++
		record.lease = lease
		update := r.updateFor(lease, apitypes.ParticipantWorkStateWorking, apitypes.ParticipantWorkReasonStopRequested)
		workUpdate = &update
	}
	requestedAt := *lease.stopRequestedAt
	response := apitypes.ParticipantWorkStopResponse{
		Accepted:      true,
		RegistryEpoch: r.epoch,
		ParticipantID: lease.participantID,
		UserID:        lease.userID,
		RoomID:        lease.roomID,
		ThreadRootID:  lease.threadRootID,
		LeaseID:       lease.leaseID,
		RequestID:     lease.requestID,
		TaskID:        lease.taskID,
		TaskAttempt:   lease.taskAttempt,
		State:         "stop_requested",
		RequestedAt:   requestedAt,
	}
	ref := agentruntime.TurnRef{
		RegistryEpoch: r.epoch,
		ParticipantID: lease.participantID,
		RoomID:        lease.roomID,
		ThreadRootID:  lease.threadRootID,
		LeaseID:       lease.leaseID,
		RequestID:     lease.requestID,
		RequestedAt:   requestedAt,
	}
	threadRootID := lease.threadRootID
	r.mu.Unlock()

	if workUpdate != nil {
		r.publish(*workUpdate)
	}
	if r.turnControls == nil {
		return response, r.recordTurnControlFailure(key, requestedAt, agentruntime.ErrTurnControlUnavailable)
	}
	if err := r.turnControls.StopTurn(ctx, ref); err != nil {
		if errors.Is(err, agentruntime.ErrTurnNotFound) {
			// The runtime may have rotated to a fresh lease since this record was
			// written. Resolve the live turn by request/thread before reporting a
			// control failure; Finish(stopped) on the replacement lease will record
			// its own stop intent.
			accepted, fallbackErr := r.turnControls.StopTurnByRequest(ctx, lease.participantID, lease.roomID, lease.requestID, threadRootID)
			if fallbackErr != nil {
				return response, r.recordTurnControlFailure(key, requestedAt, fallbackErr)
			}
			if accepted {
				return response, nil
			}
		}
		if !advertisedStop && errors.Is(err, agentruntime.ErrTurnNotFound) {
			return response, ErrConflict
		}
		return response, r.recordTurnControlFailure(key, requestedAt, err)
	}
	return response, nil
}

// StopAndWait is for callers that must hand off a workspace. RequestStop can
// also reach a remote controller that only acknowledges delivery of the request.
func (r *Registry) StopAndWait(ctx context.Context, participantID string, request apitypes.ParticipantWorkStopRequest) error {
	key := leaseKey{participantID: r.canonicalParticipantID(participantID), leaseID: strings.TrimSpace(request.LeaseID)}
	r.mu.Lock()
	record := r.records[key]
	var lease activeLease
	ok := record != nil && record.state == leaseStateActive
	if ok {
		lease = record.lease
	}
	r.mu.Unlock()
	if !ok || lease.roomID != request.RoomID || lease.requestID != request.RequestID {
		return ErrLeaseNotFound
	}
	if _, err := r.RequestStop(ctx, participantID, request); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-lease.done:
	}
	r.mu.Lock()
	var outcome string
	if record := r.records[key]; record != nil && record.state == leaseStateClosed {
		outcome = record.outcome
	}
	r.mu.Unlock()
	if outcome != apitypes.ParticipantWorkOutcomeStopped {
		return ErrTurnControlFailed
	}
	return nil
}

func (r *Registry) Stop(ctx context.Context, participantID, leaseID string) error {
	return r.Finish(ctx, participantID, leaseID, apitypes.ParticipantWorkOutcomeReleased)
}

func (r *Registry) Finish(_ context.Context, participantID, leaseID, outcome string) error {
	if r == nil {
		return ErrUnavailable
	}
	outcome = strings.TrimSpace(outcome)
	if outcome == "" {
		outcome = apitypes.ParticipantWorkOutcomeReleased
	}
	if outcome != apitypes.ParticipantWorkOutcomeReleased &&
		outcome != apitypes.ParticipantWorkOutcomeStopped &&
		outcome != apitypes.ParticipantWorkOutcomeStopTimedOut {
		return ErrInvalidStatus
	}
	participantID = r.canonicalParticipantID(participantID)
	leaseID = strings.TrimSpace(leaseID)
	key := leaseKey{participantID: participantID, leaseID: leaseID}
	now := r.now().UTC()

	var update *apitypes.ParticipantWorkUpdate
	r.mu.Lock()
	record := r.records[key]
	switch {
	case record != nil && record.state == leaseStateActive:
		lease := record.lease
		if outcome != apitypes.ParticipantWorkOutcomeReleased && lease.stopRequestedAt == nil {
			r.mu.Unlock()
			return ErrConflict
		}
		r.removeSubjectLocked(lease.roomID, lease.participantID, key.leaseID)
		lease.revision++
		if lease.done != nil {
			close(lease.done)
			lease.done = nil
		}
		reason := apitypes.ParticipantWorkReasonReleased
		switch outcome {
		case apitypes.ParticipantWorkOutcomeStopped:
			reason = apitypes.ParticipantWorkReasonStopped
			lease.stopState = apitypes.ParticipantWorkStopStateStopped
			lease.stopError = ""
		case apitypes.ParticipantWorkOutcomeStopTimedOut:
			reason = apitypes.ParticipantWorkReasonStopTimedOut
			lease.stopState = apitypes.ParticipantWorkStopStateTimedOut
			lease.stopError = "runtime did not confirm turn stop before the control timeout"
		default:
			lease.stopState = ""
			lease.stopError = ""
		}
		event := r.updateFor(lease, apitypes.ParticipantWorkStateIdle, reason)
		update = &event
		record.state = leaseStateClosed
		record.expiredAt = time.Time{}
		record.rejectUntil = now.Add(TombstoneTTL)
		record.outcome = outcome
		record.lease = lease
	case record != nil && record.state == leaseStateExpired:
		lease := record.lease
		if outcome != apitypes.ParticipantWorkOutcomeReleased && lease.stopRequestedAt == nil {
			r.mu.Unlock()
			return ErrConflict
		}
		if lease.done != nil {
			close(lease.done)
			lease.done = nil
		}
		lease.revision++
		reason := apitypes.ParticipantWorkReasonReleased
		switch outcome {
		case apitypes.ParticipantWorkOutcomeStopped:
			reason = apitypes.ParticipantWorkReasonStopped
			lease.stopState = apitypes.ParticipantWorkStopStateStopped
			lease.stopError = ""
		case apitypes.ParticipantWorkOutcomeStopTimedOut:
			reason = apitypes.ParticipantWorkReasonStopTimedOut
			lease.stopState = apitypes.ParticipantWorkStopStateTimedOut
			lease.stopError = "runtime did not confirm turn stop before the control timeout"
		default:
			lease.stopState = ""
			lease.stopError = ""
		}
		event := r.updateFor(lease, apitypes.ParticipantWorkStateIdle, reason)
		update = &event
		record.state = leaseStateClosed
		record.expiredAt = time.Time{}
		record.rejectUntil = now.Add(TombstoneTTL)
		if record.outcome == "" {
			record.outcome = outcome
		}
		record.lease = lease
	case record != nil && record.state == leaseStateRetired:
		// Retirement already emitted a terminal stop_timed_out update when a
		// stop intent was pending. A late runtime confirmation is therefore
		// idempotent, while an unrequested stopped outcome stays a conflict.
		if outcome != apitypes.ParticipantWorkOutcomeReleased &&
			record.outcome != apitypes.ParticipantWorkOutcomeStopTimedOut {
			r.mu.Unlock()
			return ErrConflict
		}
		if outcome != apitypes.ParticipantWorkOutcomeReleased {
			r.mu.Unlock()
			return nil
		}
		record.state = leaseStateClosed
		record.retiredAt = time.Time{}
		record.rejectUntil = now.Add(TombstoneTTL)
		record.outcome = outcome
		record.lease = activeLease{participantID: key.participantID, leaseID: key.leaseID}
	case record != nil && record.state == leaseStateClosed:
		record.rejectUntil = maxTime(record.rejectUntil, now.Add(TombstoneTTL))
		if record.outcome == "" {
			record.outcome = outcome
		}
	default:
		r.records[key] = &leaseRecord{
			state:       leaseStateClosed,
			rejectUntil: now.Add(TombstoneTTL),
			outcome:     outcome,
		}
	}
	r.mu.Unlock()

	if update != nil {
		r.publish(*update)
		if outcome == apitypes.ParticipantWorkOutcomeStopped {
			r.recordParticipantTurnStopped(*update)
		}
	}
	return nil
}

func (r *Registry) recordTurnControlFailure(key leaseKey, requestedAt time.Time, cause error) error {
	state := apitypes.ParticipantWorkStopStateFailed
	reason := apitypes.ParticipantWorkReasonStopFailed
	publicErr := ErrTurnControlFailed
	if errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, context.Canceled) {
		state = apitypes.ParticipantWorkStopStateTimedOut
		reason = apitypes.ParticipantWorkReasonStopTimedOut
		publicErr = ErrTurnControlTimedOut
	}
	errorText := strings.TrimSpace(cause.Error())
	if len(errorText) > 1024 {
		errorText = errorText[:1024]
	}

	var update *apitypes.ParticipantWorkUpdate
	r.mu.Lock()
	record := r.records[key]
	if record != nil && (record.state == leaseStateActive || record.state == leaseStateExpired) {
		lease := record.lease
		if lease.stopRequestedAt != nil && lease.stopRequestedAt.Equal(requestedAt) {
			lease.stopState = state
			lease.stopError = errorText
			lease.revision++
			record.lease = lease
			if record.state == leaseStateActive {
				event := r.updateFor(lease, apitypes.ParticipantWorkStateWorking, reason)
				update = &event
			}
		}
	}
	r.mu.Unlock()
	if update != nil {
		r.publish(*update)
	}
	return fmt.Errorf("%w: %v", publicErr, cause)
}

func (r *Registry) Sweep(now time.Time) {
	if r == nil {
		return
	}
	now = now.UTC()
	events := make([]apitypes.ParticipantWorkUpdate, 0)
	retiredNotices := make([]*retiredStopNotice, 0)
	r.mu.Lock()
	for key, record := range r.records {
		switch record.state {
		case leaseStateActive:
			lease := record.lease
			if lease.expiresAt.After(now) {
				continue
			}
			r.removeSubjectLocked(lease.roomID, lease.participantID, key.leaseID)
			lease.revision++
			// Expiry must not erase the lease: the runtime may still be alive.
			// Within ExpiredLeaseRetention Renew restores the exact same record
			// with rev+1 and full capabilities/status/stop state. After the
			// grace window the payload is retired and Renew returns 404 so the
			// runtime rotates to a fresh lease ID; the retired ID is never
			// recreated at revision 1.
			if lease.done != nil {
				close(lease.done)
				lease.done = nil
			}
			record.state = leaseStateExpired
			record.lease = lease
			record.expiredAt = now
			events = append(events, r.updateFor(lease, apitypes.ParticipantWorkStateIdle, apitypes.ParticipantWorkReasonExpired))
		case leaseStateExpired:
			if !record.expiredAt.IsZero() && now.Sub(record.expiredAt) >= ExpiredLeaseRetention {
				// Keep a lightweight retired tombstone instead of deleting the
				// record immediately so late lifecycle calls are rejected with
				// 410 until RetiredLeaseRetention clears the full record.
				if notice := r.retireLocked(key, record, now); notice != nil {
					retiredNotices = append(retiredNotices, notice)
				}
			}
		case leaseStateRetired:
			if !record.retiredAt.IsZero() && now.Sub(record.retiredAt) >= RetiredLeaseRetention {
				r.forgetLocked(key, now)
				delete(r.records, key)
			}
		case leaseStateClosed:
			if !record.rejectUntil.After(now) {
				r.forgetLocked(key, now)
				delete(r.records, key)
			}
		}
	}
	if len(r.forgotten) > 0 && (r.forgottenSweptAt.IsZero() || now.Sub(r.forgottenSweptAt) >= forgottenSweepInterval) {
		for key, forgottenAt := range r.forgotten {
			if !forgottenAt.IsZero() && now.Sub(forgottenAt) >= ForgottenLeaseRetention {
				delete(r.forgotten, key)
			}
		}
		r.forgottenSweptAt = now
	}
	r.mu.Unlock()

	for _, event := range events {
		r.publish(event)
	}
	for _, notice := range retiredNotices {
		r.finishRetiredStop(notice)
	}
}

func (r *Registry) Run(ctx context.Context) {
	if r == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(JanitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.Sweep(now)
		}
	}
}

func (r *Registry) ActiveCount(roomID, participantID string) int {
	if r == nil {
		return 0
	}
	participantID = r.canonicalParticipantID(participantID)
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.activeBySubject[strings.TrimSpace(roomID)][participantID])
}

// ActiveWork returns exact, unexpired leases for task-scoped stop control.
func (r *Registry) ActiveWork(roomID string) []apitypes.ParticipantWorkUpdate {
	return r.activeWork(&roomID)
}

// ActiveWorkSnapshot restores stop controls after a reconnect or an event gap.
// Use the same view as the room-specific API, without changing empty room IDs.
func (r *Registry) ActiveWorkSnapshot() []apitypes.ParticipantWorkUpdate {
	return r.activeWork(nil)
}

func (r *Registry) activeWork(roomID *string) []apitypes.ParticipantWorkUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []apitypes.ParticipantWorkUpdate{}
	now := r.now()
	for _, record := range r.records {
		if record.state != leaseStateActive {
			continue
		}
		lease := record.lease
		if (roomID == nil || lease.roomID == *roomID) && lease.expiresAt.After(now) {
			out = append(out, r.updateFor(lease, apitypes.ParticipantWorkStateWorking, ""))
		}
	}
	return out
}

// ActiveWorkForParticipant returns one snapshot of the participant's active turns.
func (r *Registry) ActiveWorkForParticipant(participantID string) []apitypes.ParticipantWorkUpdate {
	participantID = r.canonicalParticipantID(participantID)
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var out []apitypes.ParticipantWorkUpdate
	for _, record := range r.records {
		if record.state != leaseStateActive {
			continue
		}
		lease := record.lease
		if lease.participantID == participantID && lease.expiresAt.After(now) {
			out = append(out, r.updateFor(lease, apitypes.ParticipantWorkStateWorking, ""))
		}
	}
	return out
}

// ActiveRooms returns current execution scope, excluding expired leases.
func (r *Registry) ActiveRooms(participantID string) []string {
	participantID = r.canonicalParticipantID(participantID)
	r.mu.Lock()
	defer r.mu.Unlock()
	rooms := map[string]bool{}
	now := r.now()
	for _, record := range r.records {
		if record.state != leaseStateActive {
			continue
		}
		lease := record.lease
		if lease.participantID == participantID && lease.expiresAt.After(now) {
			rooms[lease.roomID] = true
		}
	}
	out := make([]string, 0, len(rooms))
	for id := range rooms {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (r *Registry) validate(request ParticipantWorkLease) (activeLease, error) {
	if err := validateCapabilities(request.Capabilities); err != nil {
		return activeLease{}, err
	}
	item, ok := r.participants.Get(participant.ChannelCSGClaw, strings.TrimSpace(request.ParticipantID))
	if !ok || item.Channel != participant.ChannelCSGClaw || item.Type != participant.TypeAgent || item.LifecycleStatus != participant.LifecycleStatusActive {
		return activeLease{}, ErrParticipantNotFound
	}
	participantID := participant.CanonicalID(item.ID)
	userID := r.im.ResolveUserID(strings.TrimSpace(item.ChannelUserRef))
	if user, found := r.im.User(userID); found {
		userID = r.im.ResolveUserID(user.ID)
	} else {
		return activeLease{}, ErrParticipantNotFound
	}
	roomID := strings.TrimSpace(request.RoomID)
	room, ok := r.im.Room(roomID)
	if !ok {
		return activeLease{}, ErrRoomNotFound
	}
	isMember := slices.ContainsFunc(room.Members, func(memberID string) bool {
		return r.im.ResolveUserID(memberID) == userID
	})
	if !isMember {
		return activeLease{}, ErrNotRoomMember
	}
	return activeLease{
		participantID: participantID,
		leaseID:       strings.TrimSpace(request.LeaseID),
		userID:        userID,
		roomID:        roomID,
		threadRootID:  strings.TrimSpace(request.ThreadRootID),
		requestID:     strings.TrimSpace(request.RequestID),
		taskID:        strings.TrimSpace(request.TaskID),
		taskAttempt:   request.TaskAttempt,
		kind:          strings.TrimSpace(request.Kind),
		capabilities:  cloneStrings(request.Capabilities),
	}, nil
}

func (r *Registry) canonicalParticipantID(id string) string {
	id = strings.TrimSpace(id)
	if r != nil && r.participants != nil {
		if item, ok := r.participants.Get(participant.ChannelCSGClaw, id); ok {
			return participant.CanonicalID(item.ID)
		}
	}
	return participant.CanonicalID(id)
}

func (r *Registry) addSubjectLocked(roomID, participantID, leaseID string) {
	byParticipant := r.activeBySubject[roomID]
	if byParticipant == nil {
		byParticipant = make(map[string]map[string]struct{})
		r.activeBySubject[roomID] = byParticipant
	}
	leases := byParticipant[participantID]
	if leases == nil {
		leases = make(map[string]struct{})
		byParticipant[participantID] = leases
	}
	leases[leaseID] = struct{}{}
}

func (r *Registry) removeSubjectLocked(roomID, participantID, leaseID string) {
	byParticipant := r.activeBySubject[roomID]
	leases := byParticipant[participantID]
	delete(leases, leaseID)
	if len(leases) == 0 {
		delete(byParticipant, participantID)
	}
	if len(byParticipant) == 0 {
		delete(r.activeBySubject, roomID)
	}
}

func (r *Registry) updateFor(lease activeLease, state, reason string) apitypes.ParticipantWorkUpdate {
	update := apitypes.ParticipantWorkUpdate{
		ServerTimeMS:    r.now().UnixMilli(),
		RegistryEpoch:   r.epoch,
		LeaseID:         lease.leaseID,
		ParticipantID:   lease.participantID,
		UserID:          lease.userID,
		RoomID:          lease.roomID,
		ThreadRootID:    lease.threadRootID,
		RequestID:       lease.requestID,
		TaskID:          lease.taskID,
		TaskAttempt:     lease.taskAttempt,
		Kind:            lease.kind,
		State:           state,
		Reason:          reason,
		Revision:        lease.revision,
		ExpiresAt:       lease.expiresAt,
		Capabilities:    append([]string(nil), lease.capabilities...),
		StopRequestedAt: cloneTime(lease.stopRequestedAt),
		StopState:       lease.stopState,
		StopError:       lease.stopError,
	}
	if lease.status != nil {
		update.Status = &apitypes.ParticipantWorkStatus{
			ContextUsage:          modelcap.CloneUsage(lease.status.ContextUsage),
			ContextUsageEpoch:     lease.status.ContextUsageEpoch,
			OutputTokensPerSecond: lease.status.OutputTokensPerSecond,
			OutputRateSampledAt:   lease.status.OutputRateSampledAt,
			Sequence:              lease.status.Sequence,
			Phase:                 lease.status.Phase,
			Stage:                 lease.status.Stage,
			Thinking:              cloneThinking(lease.status.Thinking),
		}
	}
	return update
}

func (r *Registry) publish(update apitypes.ParticipantWorkUpdate) {
	if r == nil || r.bus == nil {
		return
	}
	r.bus.Publish(Event{Type: EventTypeParticipantWorkUpdated, RoomID: update.RoomID, Work: update})
}

func sameMetadata(left, right activeLease) bool {
	return left.participantID == right.participantID &&
		left.userID == right.userID &&
		left.roomID == right.roomID &&
		left.threadRootID == right.threadRootID &&
		left.requestID == right.requestID &&
		left.taskID == right.taskID &&
		left.taskAttempt == right.taskAttempt &&
		left.kind == right.kind
}

func clampTTL(value int, explicit bool) int {
	if !explicit {
		return DefaultTTLSeconds
	}
	if value < MinTTLSeconds {
		return MinTTLSeconds
	}
	if value > MaxTTLSeconds {
		return MaxTTLSeconds
	}
	return value
}

func maxTime(left, right time.Time) time.Time {
	if left.After(right) {
		return left
	}
	return right
}
func validateStatusPatch(request apitypes.ParticipantWorkStatusPatchRequest) error {
	rate := request.OutputTokensPerSecond
	samplingStage := request.Stage == apitypes.ParticipantWorkStageGeneratingReply ||
		request.Stage == apitypes.ParticipantWorkStageThinking
	if math.IsNaN(rate) || rate < 0 || rate > 10000 ||
		(rate == 0 && request.OutputRateSampledAt != 0) ||
		(rate > 0 && (request.OutputRateSampledAt <= 0 || !samplingStage)) {
		return ErrInvalidStatus
	}
	if request.Sequence == 0 {
		return ErrInvalidStatus
	}
	if request.ContextUsage != nil && !request.ContextUsage.Valid() {
		return ErrInvalidStatus
	}
	if err := validateCapabilities(request.Capabilities); err != nil {
		return err
	}
	if request.Phase != apitypes.ParticipantWorkPhaseWorking &&
		request.Phase != apitypes.ParticipantWorkPhaseThinking {
		return ErrInvalidStatus
	}
	if request.Stage != "" {
		if !slices.Contains(request.Capabilities, apitypes.ParticipantWorkCapabilityStageV1) ||
			!validStageForPhase(request.Stage, request.Phase) {
			return ErrInvalidStatus
		}
	}
	if request.Phase == apitypes.ParticipantWorkPhaseWorking {
		if request.Thinking != nil {
			return ErrInvalidStatus
		}
		return nil
	}
	if !slices.Contains(request.Capabilities, apitypes.ParticipantWorkCapabilityThinkingStatusV1) {
		return ErrInvalidStatus
	}
	if request.Stage == apitypes.ParticipantWorkStageThinking &&
		(request.Thinking == nil || strings.TrimSpace(request.Thinking.Text) == "") {
		return ErrInvalidStatus
	}
	if request.Thinking == nil {
		return nil
	}
	if request.Stage != "" && request.Stage != apitypes.ParticipantWorkStageThinking {
		return ErrInvalidStatus
	}
	if request.Thinking.Format != apitypes.ParticipantThinkingFormatPlainText ||
		!utf8.ValidString(request.Thinking.Text) ||
		len([]byte(request.Thinking.Text)) > MaxThinkingBytes {
		return ErrInvalidStatus
	}
	return nil
}

func validStageForPhase(stage, phase string) bool {
	switch stage {
	case apitypes.ParticipantWorkStagePreparingReply,
		apitypes.ParticipantWorkStageThinking:
		return phase == apitypes.ParticipantWorkPhaseThinking
	case apitypes.ParticipantWorkStageRunningTool,
		apitypes.ParticipantWorkStageGeneratingReply:
		return phase == apitypes.ParticipantWorkPhaseWorking
	default:
		return false
	}
}

func validateCapabilities(capabilities []string) error {
	seen := make(map[string]struct{}, len(capabilities))
	for _, capability := range capabilities {
		if capability != apitypes.ParticipantWorkCapabilityThinkingStatusV1 &&
			capability != apitypes.ParticipantWorkCapabilityTurnStopV1 &&
			capability != apitypes.ParticipantWorkCapabilitySteerV1 &&
			capability != apitypes.ParticipantWorkCapabilityStageV1 {
			return ErrInvalidStatus
		}
		if _, duplicate := seen[capability]; duplicate {
			return ErrInvalidStatus
		}
		seen[capability] = struct{}{}
	}
	return nil
}

func mergeCapabilities(current, advertised []string) ([]string, bool) {
	if len(advertised) == 0 {
		return cloneStrings(current), true
	}
	if !capabilitiesExtend(current, advertised) {
		return nil, false
	}
	return cloneStrings(advertised), true
}

func cloneStrings(source []string) []string {
	if source == nil {
		return nil
	}
	return append([]string(nil), source...)
}

func capabilitiesExtend(current, next []string) bool {
	for _, capability := range current {
		if !slices.Contains(next, capability) {
			return false
		}
	}
	return true
}

func cloneThinking(source *apitypes.ParticipantThinkingStatus) *apitypes.ParticipantThinkingStatus {
	if source == nil {
		return nil
	}
	copy := *source
	return &copy
}

func cloneTime(source *time.Time) *time.Time {
	if source == nil {
		return nil
	}
	copy := *source
	return &copy
}
