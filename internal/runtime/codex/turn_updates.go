package codex

import (
	"context"
	"errors"
	"fmt"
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
	inputs         contract.TurnInputUpdates
	timer          *time.Timer
	due            <-chan time.Time
	through        uint64
	steerThrough   uint64
	waitCompaction bool
}

func (u *appServerTurnUpdates) schedule() {
	if u.inputs.Ready == nil || u.due != nil {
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
	if errors.Is(err, context.DeadlineExceeded) {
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
	if text == "" && steerText == "" {
		return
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
	raw, err := live.appClient.probe(requestCtx, "turn/steer", params)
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
		}
		return
	}
	if steerText != "" && u.inputs.SteerDone != nil {
		u.inputs.SteerDone(steerThrough, classifySteerError(err))
	}
	var rpcErr appServerRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == appServerRPCMethodNotFound {
		u.inputs.Ready = nil
		u.inputs.Latest = nil
		u.inputs.LatestSteer = nil
	}
}
