# Model context management

CSGClaw resolves model context capacity per provider and model.
Codex and DSH consume this metadata..

## Configuration

The existing provider APIs return `model_metadata`, keyed by model ID, with `context_window`, `context_source`, and `max_output_tokens` when the provider advertises an output limit.
The read-only `model_defaults` map supplies automatic capacities for reset previews before saving.
Provider updates accept `model_overrides`, keyed by model ID, with an optional `context_window` field.
An empty override map restores automatic settings for all models of that provider.
A zero or omitted context override restores automatic capacity for that model.
Provider refresh retains user overrides, and changing the endpoint invalidates discovered metadata.

Resolution precedence is user override, provider deployment metadata, the common-model name catalog, and the default.
The unknown-model capacity is 200,000 tokens.
The catalog matches common GPT, Claude, DeepSeek, Qwen, GLM, Gemini, Kimi, MiniMax, MiMo and OpenCSG Agentic names across providers, including namespaces, punctuation, dates and serving suffixes.
These are reference capacities; provider-reported limits and user overrides take precedence, and unrecognized versions retain the default.
Catalog sources are recorded alongside the entries in `internal/modelcap/catalog.go`.
The shared local catalog also supplies the publisher's 393,216-token output capacity for DeepSeek Flash, V4 Flash, V4.1 Flash (including the 1017 snapshot), and V4 Pro when discovery omits an output limit.
An advertised deployment output limit always wins, including smaller limits. Unknown models retain the conservative runtime fallback.
Provider extensions `context_window` and `context_length` are supported; their presence is not assumed for standard OpenAI model lists.

Settings are persisted with the existing provider state and apply to all referencing agents.
Affected Codex and DSH agents are marked as requiring configuration application, then the existing lifecycle gate drains active work before restarting the runtime without deleting its history.
A failed or timed-out restart retains the pending flag and existing conversation.

## Runtime behavior

Codex receives the capacity and a 75 percent auto-compaction threshold in its managed catalog and configuration.
Its installed protocol does not expose a reliable off switch, so the UI describes automatic compaction as enabled without offering a nonfunctional toggle.
On a recognized context overflow, CSGClaw waits for the failed native turn, compacts once, then continues with empty input only if no assistant output or tool execution has occurred.
The user message is never appended a second time.

The Codex runtime adapter does not impose initial-response, inactivity, or total-duration limits.
Reasoning deltas, MCP progress, token updates, and compaction lifecycle events are recorded as turn activity.
A turn ends on native completion or failure, caller cancellation, or runtime process exit.

DSH receives `contextWindow` through its native model settings.
DSH caps each request's output at the smallest of the provider's advertised output limit, 65,536 tokens, and one quarter of the resolved context window.
When neither discovery nor the local catalog provides an output limit, DSH budgets 65,536 tokens for OpenCSG Auto and its routing presets and 8,192 tokens for other models.
Both defaults remain bounded by one quarter of the context window.
With the default 200,000-token context window, Auto gets 50,000 output tokens per request.
The full 65,536-token budget requires a context window of at least 262,144 tokens.
For the known DeepSeek entries, the local output capacity raises DSH's initial budget to 65,536 tokens when the context window allows it, without changing its reasoning effort.
When DSH reaches the output limit without a presented file, the turn fails with `output_token_limit` even if the model has already streamed partial text.
Files already presented by DSH remain available if the final explanation is cut short.
There is no automatic retry or continuation after output truncation. The transcript and reasoning remain available for the user's next action.
Native turn failures are forwarded separately because ACP can project a model failure as `end_turn`.
Output limits include model reasoning and do not reserve tokens for a visible answer. A larger budget cannot guarantee an answer.
Codex shares resolved model metadata but keeps its native Responses request defaults. CSGClaw does not impose DSH's output budget on Codex.
Providers can publish each deployment's output limit as `max_output_tokens` in its `/models` entry.
Refresh an existing provider to discover its current output limit.
Its managed compaction patch sets `thresholdRatio: 0.75` and `maxOverflowRetries: 1`.
The Agent runtime option `auto_compact` accepts `enabled` (default) or `disabled`.
The small managed ACP bridge forwards DSH's existing compaction lifecycle events; it does not implement a second compaction mechanism.

## Reporting context limits to session clients

The provider adapter preserves explicit context errors and recognizes vLLM
validation errors before the proxy replaces their text with a safe message.
For missing or generic request codes, only use a known validation format
whose token counts confirm that the input leaves no generation room or
that the requested input and output exceed the effective window. An HTTP
400 alone, a token budget alone, or the advertised capacity cannot establish
this. The limit may come from the model or a deployment override such as
`max-model-len`. The error cannot establish which setting caused it.

Keep the existing runtime recovery policy. If the turn ultimately fails
with `context_length_exceeded`, the session endpoint reports that code in
a JSON 400 or in the existing SSE error event after streaming has started.
Use a safe message and preserve the session's request ID, stream termination
order and attachment handling. Other failures retain their current mappings.
Do not derive a context error from arbitrary user or tool text.

The mapping is local to each request. It needs no additional requests,
shared state, permission changes, stored data or migration. Older clients
can still display the error message. Reverting the mapping restores the
previous generic response. Tests must cover both transports, successful
responses, input and combined token boundaries, unrelated validation errors,
and the absence of provider diagnostics in the new error responses.

### Streaming model bridge

Codex treats an isolated SSE `error` followed by EOF as a disconnected
stream. It may retry the same request and eventually report `runtime_failed`.
For a confirmed context overflow, both the Responses proxy and the Chat
Completions adapter must emit a terminal `response.failed` event with
`response.status = failed`, `response.error.code = context_length_exceeded`
and a safe message. Discard the upstream diagnostic. Direct bridge consumers
that handle only `error` must also handle this event.

For an explicitly configured Chat Completions upstream, check for the
same context error before translating a chunk to Responses. End forwarding
on that error so a trailing `[DONE]` cannot complete an unfinished answer.
Keep earlier deltas and leave the reverse translation direction unchanged.

Only the model bridge changes. Keep the outer session SSE protocol, HTTP
errors, WebSockets, other error categories and successful streams unchanged.
The runtime owns compaction and recovery. A recovered turn still succeeds.
For a terminal failure the Worker copies the turn code into the existing
receipt and completion frame for the same run. The control plane publishes
that code as `error_code`. No credentials, identity or authorization change.

Use the existing per-stream writer and cancellation path. Add no shared
state, retries, persistence or migration. Rolling back the bridge restores
the former disconnected-stream behavior for new requests. Verify both
adapters, including data-only errors, a stream already in progress, ordinary
failures and redaction. Exercise the managed Worker with a local model and
bundled Codex to check successful output and the terminal code after recovery.

## Context usage

The existing participant work status carries `context_usage` separately from tools and thoughts.
Snapshots are isolated by native session and business turn and use the same revision-controlled status delivery and reconnect snapshots.
Codex contributes the latest request's token usage rather than its cumulative total; DSH contributes ACP `used` and `size`.
For Codex, the indicator uses the full capacity from the currently applied model profile, matching provider settings and the 75 percent compaction threshold.
Codex's internal 95 percent usable budget remains unchanged and is not used as the display denominator.
For DSH, the native ACP window is used when supplied, otherwise the applied profile capacity is used.
Before runtime reporting, usage is unknown rather than zero.
A completed compaction invalidates the old occupancy until a fresh reading is available.

Agent model selection forms do not display context metadata.
The provider list shows compact model rows with editable K/M token capacities, pending-change badges, refresh feedback and save progress.
UI units use 1K = 1,000 tokens and 1M = 1,000,000 tokens; token counts are not byte sizes.
Each row refreshes provider discovery with progress and success or failure feedback while preserving user overrides.
Restore automatic settings is available inside the capacity editor.
Image generation models show their purpose instead of a default chat window.
The image generation request does not consume this context setting; image size limits belong to the image service and delivery path.
Editing preserves the exact token count and the API continues to store integer tokens.

The 16-pixel ring remains in the conversation composer while idle and supports hover and keyboard focus.
The IM service persists the latest main-conversation report per room and Agent in the room's `context_usage` metadata and returns it through bootstrap and room responses.
Accepted reports atomically update only the metadata index without rewriting transcripts or accumulating usage history.
Identical reports and work heartbeats do not cause additional writes.
Refreshing the browser and restarting the service retain the last report without starting an Agent or model request.
Clearing a conversation clears its snapshot and advances its persisted usage epoch, so queued or renewed leases cannot restore an older report.
Only an explicit new usage report receives the current epoch; status-only updates preserve the previous one.
Removing a member removes that member's saved usage.
Thread reports never overwrite the main conversation's snapshot.
Group conversations use the same ring, showing the highest individual occupancy rather than adding independent context windows together.
Hovering expands a compact, scrollable list with the same statistics for each Agent, with no extra disclosure layer.
Its tooltip shows usage, remaining tokens, capacity, source, model, automatic-compaction state, report time, and estimated-data status.
Values over capacity retain their real percentage in the tooltip while the ring saturates at 100 percent.

## Verification

Run regular backend and frontend suites, plus the opt-in real-process tests with isolated local model fixtures:

```sh
CSGCLAW_TEST_CODEX_BINARY="$PWD/bin/codex" go test ./internal/runtime/codex -run 'Test(ContextUsage|TurnActivity)BundledCodexE2E' -count=1
CSGCLAW_TEST_DSH_BINARY=/absolute/path/to/dsh go test ./internal/runtime/dsh -run TestContextUsageNativeDSHE2E -count=1
```

The `TestNativeCodexContextReportingE2E` fixture also starts Codex directly and compares raw token notifications with CSGClaw snapshots.
It verifies the full-window display, provider-reported usage above capacity, and high cumulative consumption with low current occupancy.
No real model credentials are needed for these fixtures.
A single oversized input, non-reducible history, or failed summary can still exceed the model capacity; no chat history is silently deleted to hide that failure.

Thread start and resume explicitly set the same capacity and compaction threshold, overriding settings retained in older threads.
Codex provider errors never trigger Chat Completions fallback or poison the Responses capability cache.
