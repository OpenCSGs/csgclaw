package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
)

const (
	turnUpdateBatchDelay = 500 * time.Millisecond
	turnUpdateTimeout    = 2 * time.Second
)

type appServerTurnUpdates struct {
	stalled        bool
	inputs         contract.TurnInputUpdates
	timer          *time.Timer
	due            <-chan time.Time
	through        uint64
	steerThrough   uint64
	noticeDeferred int
	waitCompaction bool
	// steerUnsupported is set once the app-server reports that turn/steer does
	// not exist. Guidance queued after that point is answered without another
	// request so its caller does not wait out the receipt timeout.
	steerUnsupported bool
}

func (u *appServerTurnUpdates) schedule() {
	if (u.inputs.Ready == nil && !u.stalled) || u.due != nil {
		return
	}
	if u.timer == nil {
		u.timer = time.NewTimer(turnUpdateBatchDelay)
	} else {
		u.timer.Reset(turnUpdateBatchDelay)
	}
	u.due = u.timer.C
}

func (u *appServerTurnUpdates) stop() {
	if u.timer != nil {
		u.timer.Stop()
	}
}

// classifySteerError turns the Codex rejections that are part of the normal
// turn lifecycle into caller-visible outcomes. Measured against Codex 0.159:
//   - -32601 method not found means the runtime predates turn/steer; the
//     guidance was not delivered and the caller must fall back to queueing.
//   - -32600 "no active turn to steer" or "expected active turn id ... but
//     found ..." means the turn finished or was replaced before the request
//     landed; the caller must queue instead.
//   - -32603 ActiveTurnNotSteerable means a compaction turn owns the thread;
//     the caller must wait or queue, never start a new turn.
func classifySteerError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		// A pipe write deadline fires on the same instant as the context, and it can
		// win the race: the write then answers os.ErrDeadlineExceeded while ctx.Err()
		// is still nil. The frame may be half-written, so it is the same uncertain
		// outcome, not an ordinary rejection the caller should retry blindly.
		return fmt.Errorf("%w: %v", contract.ErrSteerUncertain, err)
	}
	var rpcErr appServerRPCError
	if !errors.As(err, &rpcErr) {
		return err
	}
	message := strings.ToLower(rpcErr.Message)
	switch {
	case rpcErr.Code == appServerRPCMethodNotFound:
		return fmt.Errorf("%w: %v", contract.ErrSteerUnsupported, err)
	case rpcErr.Code == appServerRPCInvalidRequest &&
		(strings.Contains(message, "no active turn") || strings.Contains(message, "expected active turn id")):
		return fmt.Errorf("%w: %v", contract.ErrNoActiveTurn, err)
	case rpcErr.Code == appServerRPCInternalError && strings.Contains(message, "activeturnnotsteerable"):
		return fmt.Errorf("%w: %v", contract.ErrTurnNotSteerable, err)
	default:
		return err
	}
}

func (u *appServerTurnUpdates) flush(ctx context.Context, live *liveSession, waiter *appServerTurnWaiter) {
	u.due = nil
	turnID := waiter.currentTurnID()
	_, completed := waiter.terminalResult()
	if completed || ctx.Err() != nil || turnID == "" || live.appClient == nil || waiter.hasStructuredOutputBoundary() {
		return
	}
	live.mu.Lock()
	compacting := live.contextUsage[waiter.threadID].Compacting
	live.mu.Unlock()
	u.waitCompaction = compacting
	if compacting {
		return
	}
	through, text := uint64(0), ""
	if u.inputs.Latest != nil {
		through, text = u.inputs.Latest(u.through)
	}
	steerThrough, steerText := uint64(0), ""
	if u.inputs.LatestSteer != nil {
		steerThrough, steerText = u.inputs.LatestSteer(u.steerThrough)
	}
	if u.stalled {
		if text == "" && steerText == "" {
			text = "The same tool returned the same result repeatedly. Check progress and change strategy or report the blocker. Do not repeat side effects."
			through = u.through
			u.stalled = false
		} else {
			u.schedule()
		}
	}
	if text == "" && steerText == "" {
		return
	}
	if u.steerUnsupported {
		// Nothing this flush carries can reach the runtime. The notice simply
		// stays unread; the steer has a caller waiting on its receipt.
		if steerText != "" && u.inputs.SteerDone != nil {
			u.steerThrough = steerThrough
			u.inputs.SteerDone(steerThrough, fmt.Errorf("%w: turn/steer is not available on this app-server", contract.ErrSteerUnsupported))
		}
		return
	}
	// Bounded fairness between the two streams. A steer always displaces the
	// notice, so a stream of steers faster than the batch delay would starve the
	// notice forever. Once a notice has lost one round, send the notice alone:
	// the steer stays in its queue until the runtime accepts it, so the next
	// flush still delivers it. Each stream is then at most one round late.
	withheldSteer := false
	if text == "" {
		u.noticeDeferred = 0
	} else if steerText != "" && u.noticeDeferred > 0 {
		withheldSteer = true
		steerText = ""
	}
	// Guidance and unread notices travel in separate requests. Mixing them
	// would attribute a rejection to the wrong text and would hold the notice
	// back when only the steer is rejected.
	input := make([]map[string]any, 0, 2)
	includedNotice := false
	if steerText != "" {
		input = append(input, map[string]any{"type": "text", "text": steerText})
	} else if text != "" {
		input = append(input, map[string]any{"type": "text", "text": text})
		includedNotice = true
	}
	// A steer takes this request; the notice it displaced has to be re-armed
	// explicitly. The Ready signal is a one-slot buffer, so the event that
	// carried this notice was already consumed and will not fire again.
	deferredNotice := text != "" && steerText != ""
	params := map[string]any{
		"threadId":       waiter.threadID,
		"expectedTurnId": turnID,
		"input":          input,
	}
	if steerText != "" {
		params["clientUserMessageId"] = fmt.Sprintf("csgclaw-steer-%d", steerThrough)
	}
	requestCtx, cancel := context.WithTimeout(ctx, turnUpdateTimeout)
	defer cancel()
	// A probe is limited to one pipe write (512 bytes) so a timeout cannot leave
	// a partial frame behind. User guidance is caller-authored and may be far
	// longer than that envelope, so it takes the ordinary request path and
	// waits for the response.
	call := live.appClient.probe
	if steerText != "" {
		call = live.appClient.request
	}
	raw, err := call(requestCtx, "turn/steer", params)
	acceptedTurnID := ""
	if err == nil && steerText != "" {
		// The turn id is a best-effort echo: older app-servers may omit it or
		// name it differently. A successful RPC already means acceptance, so an
		// empty echo must not be reported as a failure.
		acceptedTurnID = appServerTurnIDFromResult(raw)
		if acceptedTurnID != "" && acceptedTurnID != turnID {
			err = fmt.Errorf("turn/steer accepted turn %q, expected %q", acceptedTurnID, turnID)
		}
	}
	diagnostics.From(ctx).Capture("runtime.turn_update", map[string]any{
		"through": through, "steer_through": steerThrough, "accepted": err == nil,
		"accepted_turn_id": acceptedTurnID,
	})
	if err == nil {
		if steerText != "" {
			u.steerThrough = steerThrough
			if u.inputs.SteerDone != nil {
				u.inputs.SteerDone(steerThrough, nil)
			}
		}
		if includedNotice {
			u.through = through
			u.noticeDeferred = 0
		}
		if deferredNotice {
			u.noticeDeferred++
			u.schedule()
		} else if withheldSteer {
			// The notice took this round; the steer is still queued.
			u.schedule()
		}
		return
	}
	// Classify even when this round only carried a notice: the request still
	// names expectedTurnId, so a lifecycle rejection tells the failure branch
	// below that re-arming would just retry a turn that is gone.
	classified := classifySteerError(err)
	if steerText != "" && u.inputs.SteerDone != nil {
		u.inputs.SteerDone(steerThrough, classified)
	}
	var rpcErr appServerRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == appServerRPCMethodNotFound {
		// Keep the inputs wired: a later steer on this turn still has to be
		// answered, and the next flush does that without another request.
		u.steerUnsupported = true
		return
	}
	// A finished turn is the only failure that makes re-arming pointless: its
	// notice belongs to the next turn. A compaction rejection (-32603,
	// ActiveTurnNotSteerable) leaves this turn running, so the notice this
	// request displaced still has to be flushed. A missing turn/steer method is
	// handled above: notices ride the same RPC, so nothing can be re-armed.
	if errors.Is(classified, contract.ErrNoActiveTurn) {
		return
	}
	if deferredNotice {
		u.schedule()
		return
	}
	if withheldSteer {
		// The steer was held back rather than refused, so give it the next round
		// instead of retrying the notice that just failed.
		u.noticeDeferred = 0
		u.schedule()
	}
}
