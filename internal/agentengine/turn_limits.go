package agentengine

import (
	"context"
	"fmt"
	"strings"

	"sync"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/modelusage"
)

// Apply limits after admission so waiting behind another turn is free. Keep
// the cause on the running turn, including when the native runtime reports an
// ordinary interruption in response to cancellation.
func runWithLimits(ctx context.Context, adapter conversationRuntimeAdapter, request TurnRequest, sink EventSink) TurnResult {
	if request.Current != nil && !request.Current() {
		return TurnResult{Status: TurnCanceled}
	}
	limits := request.Limits
	if limits == (contract.TurnLimits{}) {
		return adapter.Run(ctx, request, sink)
	}
	if limits.Duration > 0 {
		deadline := &TurnError{Code: contract.ErrorTurnTimeout, Limit: int64(limits.Duration.Seconds()), Message: fmt.Sprintf("turn time limit reached (%s)", limits.Duration)}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, limits.Duration, deadline)
		defer cancel()
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var mu sync.Mutex
	seen := make(map[string]bool)
	var progress contract.WorkerCheckpoint
	progress.TurnID = request.ID
	if request.Checkpoint != nil {
		if err := request.Checkpoint(progress, false); err != nil {
			return TurnResult{Status: TurnFailed, Error: err}
		}
	}
	count := 0
	guard := EventSinkFunc(func(eventCtx context.Context, event TurnEvent) error {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emitTurnEvent(eventCtx, sink, event); err != nil {
			return err
		}
		if event.Recovered {
			return nil
		}
		if limits.Tools > 0 && event.Kind == TurnEventToolCallStart && event.Tool != nil {
			if id := event.Tool.ID; id != "" {
				if seen[id] {
					return nil
				}
				seen[id] = true
			}
			count++
			progress.Tools = int64(count)
			progress.Step = event.Tool.Kind
			if count >= limits.Tools {
				stop(&TurnError{Code: contract.ErrorToolLimit, Limit: int64(limits.Tools), Message: fmt.Sprintf("turn tool call limit reached (%d)", count)})
			}
		}
		if limits.Tokens > 0 && event.Activity != nil && event.Activity.Kind == modelusage.Kind {
			if usage := modelusage.Decode(event.Activity.Payload); usage != nil && usage.Known {
				progress.Tokens = max(progress.Tokens, usage.Total)
				if usage.Total >= limits.Tokens {
					stop(&TurnError{Code: contract.ErrorTurnUsageLimit, Limit: limits.Tokens, Message: fmt.Sprintf("turn token limit reached (%d of %d)", usage.Total, limits.Tokens)})
				}
			}
		}
		if request.Checkpoint != nil {
			if event.Kind == contract.TurnEventTextDelta && event.Text != "" {
				if event.TextSnapshot {
					progress.Note = ""
				}
				progress.Note += event.Text
				if len(progress.Note) > 2048 {
					progress.Note = strings.ToValidUTF8(progress.Note[len(progress.Note)-2048:], "")
				}
			}
			if event.Kind == TurnEventToolCallStart || event.Activity != nil && event.Activity.Kind == modelusage.Kind {
				if err := request.Checkpoint(progress, false); err != nil {
					stop(err)
				}
			}
		}
		return ctx.Err()
	})
	result := adapter.Run(ctx, request, guard)
	if request.Checkpoint != nil {
		mu.Lock()
		err := request.Checkpoint(progress, true)
		mu.Unlock()
		if err != nil && err.Code != contract.ErrorTaskBudget {
			stop(err)
		}
	}
	if limit, ok := context.Cause(ctx).(*TurnError); ok {
		result.Status, result.Error = TurnFailed, limit
		result.Output = ""
		result.Dispatched = true
	}
	return result
}
