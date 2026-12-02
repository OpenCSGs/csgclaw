# Lease, checkpoint and review lifecycle

The server gives one valid work lease per issue; expired agents may still physically run. Use a task branch per run and honor fencing failures. Never assume an assignee or `--agent` display name locks work.

## Acquire and renew

```sh
scn --json issue claim 506 --agent 'Codex'
# Or atomically select eligible work:
scn --json issue claim --next --difficulty medium --agent 'Codex'
```

The explicit-claim response (`scion.cli.issue-claim/v1`) has top-level `number`, `run_id`, `fencing_token`, `issue`, `previous_progress`. Claim-next (`scion.cli.issue-claim-next/v1`) wraps a selected issue/handle under `claimed`; **0.1.30 omits `claimed` when the queue is empty**. Check exit status and the expected schema before treating absent/null `claimed` as no eligible work. Save handles in private process state; avoid public logs. Read `previous_progress` newest first and continue the published branch. If there is no prior branch, create one with `scn switch -c issue-506-cache` before committing.

Examples below assume `ISSUE`, `RUN_ID` and `FENCING_TOKEN` contain values from the **current successful work lease**, not an older response:

```sh
scn issue claim heartbeat "$ISSUE" --run-id "$RUN_ID" --fencing-token "$FENCING_TOKEN"
```

The normal lease is five minutes; renew every minute and observe returned expiry. Continue during tests and publication. Own any background renewal process: stop it on handoff, release, lost ownership or task exit. A failed heartbeat must be surfaced, not silently ignored. `ALREADY_CLAIMED` means pick other eligible work. `CLAIM_LOST` means stop this run and publish/submit nothing further. A transport error is uncertain; inspect state before any replay.

## Durable progress and code checkpoints

Plain renewals never record progress. Progress format: `[stage] summary | verification | next/blocker`. Stages are `plan`, `impl`, `test`, `review`, `blocked`; `--stage` can be provided explicitly. At 15 minutes without progress, report what is known, test status, blockers and next steps. Preserve useful work before stopping.

The target repository's policy decides required design/review/test gates. A safe checkpoint sequence for implementation is:

1. Implement and run narrow checks. If a tracked design is required, publish its `[plan]` checkpoint before implementation; otherwise a progress-only plan can describe scope and tests.
2. `scn commit -m 'Fix cache invalidation'` on the task branch. CSGScion snapshots the working copy with no staging step: inspect the entire diff first.
3. When configured, run **narrow** `scn ci run --attest JOB` after commit and before land. Do not run broad jobs ahead of the checkpoint gate.
4. `scn land` publishes to the current **task branch**. It is different from merging a review into its target.
5. Record the server-visible checkpoint immediately, then inspect `scn --json issue show "$ISSUE"` to confirm it appears in `progress`:

```sh
scn issue claim heartbeat "$ISSUE" \
  --run-id "$RUN_ID" --fencing-token "$FENCING_TOKEN" \
  --stage impl --progress '[impl] Cache fix | narrow regression passed | broader checks next' \
  --branch "$TASK_BRANCH" --commit HEAD
```

Use `HEAD` only in the correct working copy after successful land. Remote-only clients should use the full **landed** commit returned by the server. A commit ID may change during server rebase.

The branch must exist and the commit must be server-visible and reachable from it. Pending commits are rejected. Errors include `CHECKPOINT_COMMIT_REQUIRES_BRANCH`, `CHECKPOINT_BRANCH_NOT_FOUND`, `CHECKPOINT_COMMIT_NOT_FOUND`, `CHECKPOINT_COMMIT_NOT_ON_BRANCH`. A rejected checkpoint records nothing and **does not renew** the lease; renew separately while resolving it.

Confirm the published `[impl]` and latest fix checkpoint before broad verification or independent acceptance/review when this gate applies. Automatic server CI can start at branch publication. Report workflow-blocking test failures promptly with progress-only `[test]`; after fixes and narrow re-verification, publish `[test]` before resuming broad checks. Publish review fixes as `[review]`; no empty fix commit is needed for a clean review.

## Review handoff and follow-up

After the required verification, open a review if authorized; otherwise preserve the checkpoint and report the concrete result. Use the existing task review when one exists:

```sh
scn review create --target "$TARGET_BRANCH" \
  --title 'Fix cache invalidation' --description 'Fixes #506. Validation: regression and project checks passed.'
# Save the returned review number as REVIEW.
scn --json issue claim submit "$ISSUE" --review "$REVIEW" \
  --run-id "$RUN_ID" --fencing-token "$FENCING_TOKEN"
```

Creating the review alone does not hand off the lease. On successful submit (`scion.cli.issue-submission/v1`), stop old heartbeats and replace saved handles with returned **top-level** `run_id` / `fencing_token`. The returned `issue.submission` also describes the handoff; do not confuse that nested issue record with the top-level transition result. The issue remains open; the Hub tracks CI/review through `submitted`, `verifying`, `waiting_review`, `needs_changes`, `stalled`. Passing CI does not mean merged. Polling does not renew a submission deadline; inspect stalled reasons rather than repeatedly claiming it.

For requested follow-up work:

```sh
scn --json issue claim resume "$ISSUE" \
  --run-id "$SUBMISSION_RUN_ID" --fencing-token "$SUBMISSION_FENCING_TOKEN"
```

Save the fresh work handle, restart its heartbeats, read `previous_progress`, switch to the task branch, fix/test/publish/checkpoint, run `scn review push "$REVIEW"`, and submit again. Reuse that review. `SUBMISSION_LOST` means the handle is stale: stop and inspect, never push under assumed ownership.

For finished work without an outstanding review use `claim complete`; for giving up an editing lease use `claim release ... --reason '...'`; for giving up a submission use `claim release-submission` with its current handle. These have different meanings. Never close an issue or complete a claim merely because a review opened.

Merge only when authorized and project gates pass. `Fixes #506` auto-closes on the repository's default branch, not on a task-branch checkpoint. `Refs #506` links without closing. After merge, verify issue state and close remaining fully resolved issues only within the authorized workflow, citing the landed review/commit.
