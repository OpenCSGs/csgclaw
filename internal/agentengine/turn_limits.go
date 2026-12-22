package agentengine

import (
	"context"
	"fmt"
	"sync"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/modelusage"
)

// Apply limits after admission so waiting behind another turn is free. Keep
// the cause on the running turn, including when the native runtime reports an
// ordinary interruption in response to cancellation.
func runWithLimits(ctx context.Context, adapter conversationRuntimeAdapter, request TurnRequest, sink EventSink) TurnResult {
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
			if count >= limits.Tools {
				stop(&TurnError{Code: contract.ErrorToolLimit, Limit: int64(limits.Tools), Message: fmt.Sprintf("turn tool call limit reached (%d)", count)})
			}
		}
		if limits.Tokens > 0 && event.Activity != nil && event.Activity.Kind == modelusage.Kind {
			if usage := modelusage.Decode(event.Activity.Payload); usage != nil && usage.Known && usage.Total >= limits.Tokens {
				stop(&TurnError{Code: contract.ErrorTurnUsageLimit, Limit: limits.Tokens, Message: fmt.Sprintf("turn token limit reached (%d of %d)", usage.Total, limits.Tokens)})
			}
		}
		return ctx.Err()
	})
	result := adapter.Run(ctx, request, guard)
	if limit, ok := context.Cause(ctx).(*TurnError); ok {
		result.Status, result.Error = TurnFailed, limit
		result.Output = ""
		result.Dispatched = true
	}
	return result
}
