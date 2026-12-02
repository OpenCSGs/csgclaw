---
name: scion
description: Use CSGScion source control through scn or repository MCP, including issue triage, ready queues, Epic dependencies, lease-based issue claims, progress checkpoints, code reviews and CI. Use for repositories hosted on CSGScion and requests about scn; distinguish native CSGScion working copies from Git clones.
---

# CSGScion community workflow

Help developers and agents turn CSGScion issues into verifiable changes. Follow the user's scope and the target repository's instructions. A request to inspect an issue does not authorize claiming, editing or submitting it. Reuse existing authorization; creating a review and merging it are separate actions.

## Establish context

- Read the target project's `AGENTS.md` and build/test instructions. Detect `.scion/` or `.git/` at the checkout root, including ancestor directories. Native CSGScion working copies use `scn`; Git clones use Git for working-copy operations. Never initialize Git in `.scion/`, delete `.scion/`, or assume a staging area.
- Run `scn --version` and relevant `--help`. Examples were verified with **scn 0.1.30**; check installed help before using newer or missing options. If absent, use the project's installation method or [setup](references/setup.md). Do not upgrade or change global configuration just to inspect a repository.
- In a native checkout, inspect `scn status`, `scn diff` and `scn branch ls` before changing state. Outside a checkout, use an explicit repository URL: `scn --repo https://scion.example.com/org/app --json issue ready`. Confirm the repository and target branch instead of assuming `main`.
- Use `--json` for automation: check exit status, `schema`, and documented fields. Error JSON has `error`, `reason`, `retryable` and `exit_code`. Recognize schema-defined empty results (claim-next omits `claimed` when empty in 0.1.30); never interpret a failed request or malformed response as an empty queue.

## Choose the workflow

Read only the relevant reference:

| Task | Reference |
| --- | --- |
| Install/login, permission boundaries, use MCP without a checkout | [Setup and surfaces](references/setup.md) |
| Find/create/organize issues, dependencies, blueprints, parallel or exclusive Epic ownership | [Issues and ready queues](references/issues.md) |
| Claim, renew, checkpoint, recover, submit and resume an issue | [Claim lifecycle](references/claims.md) — read before any claim mutation |
| Sparse checkout, history/search, commit, review, CI and conflict recovery | [Code and delivery](references/delivery.md) |

For a typical implementation: inspect issue and attachments → claim → read `previous_progress` and continue its branch → implement and run narrow checks → commit and land **to the task branch** → report `[impl]` with the landed branch/commit → remaining verification/review → publish the review and submit the claim. Apply the project's tier-specific gates. A local commit or plain lease heartbeat is not a published checkpoint.

## Ownership and recovery invariants

- A claim is a lease, not an assignee. Save returned `run_id` and `fencing_token` privately and renew every minute during editing, tests and publication. Plain renewals do not record progress. Report useful progress at milestones and at least every 15 minutes during long work.
- `ALREADY_CLAIMED`: leave ownership alone and choose other eligible work. `CLAIM_LOST`: stop changes/publication for that run and submit nothing. `SUBMISSION_LOST`: stop using that submission handle and inspect current state. Never bypass these errors by reusing old tokens.
- Checkpoints reference server-visible commits reachable from the named task branch. Land first; then report. A refused checkpoint does not renew the lease: resolve the cause and renew while the handle remains valid.
- Review creation does not end ownership. `claim submit` replaces the work lease with a server-managed submission; save its **returned** handle and stop old heartbeats. `claim resume` returns a fresh work lease; use that new handle for all follow-up work.
- After a timeout or lost response to a mutation, inspect issue, progress, branch, review and CI state before retrying. Reconcile confirmed results; do not blindly recreate issues/reviews or replay a stale claim transition. If ownership cannot be established, stop mutating and explain the uncertainty.
- Keep the issue open while its review is outstanding. Use `complete` only for finished work with no outstanding review; use `release` when giving up. Merge only within the user's authorization and after project gates. After an authorized merge, verify linked issues closed; do not assume automatic closure.

## Report the result

Return issue/review links, published branch/commit, what changed, actual test results and remaining limitations. Distinguish commands executed from suggested commands. Do not expose credentials or claim handles in public issues, reviews, commits or logs.
