# Issues, dependencies and ready work

Examples assume the selected repository is already correct. Numbers and variables are placeholders; inspect returned issue numbers rather than assuming creation order.

## Discover and triage

```sh
scn --json issue ls --state all --query 'cache invalidation'
scn --json issue ready --difficulty easy --limit 20
scn --json issue ls --kind epic
scn --json issue ls --epic 500 --blocked
scn issue show 506 --download-attachments /tmp/scion-issue-506
scn --json issue tree 500
scn --json issue graph --epic 500
```

`ready` means open, non-epic, not deferred, all blockers completed and no active ownership/submission exclusion. Ordering is priority, then downstream work unblocked. Ready listing is a snapshot; only `claim` acquires ownership atomically. Check `truncated` on lists/graphs before treating them as complete. `--parent` lists direct children; `--epic` includes descendants.

Search before creating issues. Keep one actionable problem per issue, with reproduction, expected/actual result, environment, acceptance criteria, priority and difficulty. Use labels that already exist (`scn issue label ls`). For a discovered problem, preserve lineage:

```sh
scn issue create 'Cache invalidation leaves stale entries' \
  --kind bug --priority high --difficulty medium \
  --discovered-from 506 \
  --body 'Reproduction, environment, actual and expected results, evidence.' \
  --acceptance 'An invalidated entry is never returned; regression verified.'
```

Use the same fields through `issue_create` / `issue_update` over MCP; inspect their schema. Do not add the local project's severity or test policy to unrelated projects unless their guidance requires it.

## Break down an Epic

```sh
scn issue create 'Cache correctness' --kind epic --design-doc docs/design/cache.md
scn issue create 'Define cache keys' --kind task --parent 500
scn issue create 'Invalidate entries' --kind task --parent 500 --blocked-by 501
scn issue dep add 509 --blocked-by 506
scn issue epic attach 500 501 502 --dry-run
scn issue epic attach 500 501 502 --json
scn issue epic detach 500 501
```

Parent membership groups scope; `blocked_by` determines readiness. `discovered_from` is non-blocking lineage. A blocker closed as **not planned** does not unblock dependents: triage that dependency rather than marking work complete. Cycles are rejected with `DEPENDENCY_CYCLE`.

Batch attach/detach may partially succeed. Inspect each result and retry only failed items; reconcile `unknown` results before replay. Older Hubs may support dry-run but reject conditional writes as unimplemented.

Blueprints reuse committed task graphs:

```sh
scn issue blueprint ls
scn issue blueprint show feature
scn issue blueprint apply feature --var feature='Cache correctness' --dry-run
# Only after checking the preview and authorization:
scn issue blueprint apply feature --epic 500 --var feature='Cache correctness'
```

The template and variables must exist; inspect them first. If application partly succeeds, inspect returned issue numbers before retrying. MCP offers `issue_blueprint_list/show/preview/apply`; preserve the discovered `revision` across preview/apply.

## Parallel and exclusive ownership

For ordinary independent workers, each claims a ready child:

```sh
scn --json issue claim --next --epic 500 --agent 'Codex'
```

For explicitly requested exclusive work across the whole Epic:

```sh
scn --json issue claim 500 --exclusive --agent 'Codex'
# Save the returned Epic run_id privately as EPIC_RUN_ID.
scn --json issue claim --next --epic 500 --parent-run-id "$EPIC_RUN_ID" --agent 'Codex'
```

Plain claiming an Epic fails with `EPIC_REQUIRES_EXCLUSIVE`; `--exclusive` on a non-epic fails with `EXCLUSIVE_REQUIRES_EPIC`. An exclusive lease blocks descendants for other runs, including the same credential without the matching parent run ID. Keep both the Epic lease and each child lease alive. Releasing/expiring the Epic removes subtree reservation; a display name does not bypass ownership.

Do not acquire an exclusive Epic merely to inspect it or when only one child is in scope. Read [claims](claims.md) before executing these mutations.
