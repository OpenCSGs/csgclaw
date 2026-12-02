# Code, CI and delivery

## Read less, start from verified code

```sh
scn clone https://scion.example.com/org/app app --sparse src,docs --base lkg
scn sparse add tests
scn sparse ls
scn --repo https://scion.example.com/org/app cat main:src/lib.rs
scn --repo https://scion.example.com/org/app log --oneline -n 10
scn --repo https://scion.example.com/org/app grep 'cache_key'
```

A clone downloads a snapshot, not the full history. `--sparse` limits materialized paths; inspect project requirements before building. `lkg` is the verified Last Known Good baseline with branch-tip fallback when absent; `lkg:BRANCH` selects another branch's baseline. Read `scn status` to understand which baseline was actually used.

`scn workspace add ../worker-copy` can create another native working copy quickly, often by copy-on-write. Use only when independent local execution needs it and project policy permits; do not create extra copies merely to duplicate discovery. Never assign the same files to concurrent writers.

## Native edit and publish

```sh
scn status
scn diff
scn switch -c issue-506-cache
# Edit and run the project's narrow tests.
scn diff
scn commit -m 'Fix cache invalidation'
# If the repository configures attestable jobs, select narrow jobs here.
scn land
```

There is no staging area. Commit includes tracked changes and unignored new files across the working copy. Keep build outputs, secrets and temporary files outside it or properly ignored. Land publishes pending commits to the **current branch**, rebasing on the server when needed. Inspect the result and use the landed ID for checkpoints.

Before wide checks/review, publish and confirm the claim's `[impl]` checkpoint as described in [claims](claims.md). Keep the task branch linear; use the server review-update flow when needed rather than merging the target into the task branch casually.

## CI without guessing

```sh
scn ci lint
scn ci plan
scn ci run --dry-run
# After a clean commit, when the project declares attestable jobs:
scn ci run --attest lint
scn --json checks HEAD
scn ci repro ci/test
scn --json review show 12
```

`lint` and `ci/test` above are example job/check names; discover actual names first. Local runs execute repository scripts; inspect untrusted code before executing it. Attestation applies to configured `change` jobs and is tied to clean committed content. Run it after commit and before land/review publication; select narrow jobs before checkpoint gates and remaining broader jobs afterward. If no pipeline exists, report the relevant direct test commands rather than inventing CI success.

`scn ci trigger` submits native remote CI; `scn ci plan --service` previews through the service. `scn ci repro` only prints recorded reproduction commands: inspect them before execution. The optional `scn ci skill` exports the executable's dedicated CI workflow skill without installing it. Use it when deeper CI repair is needed; it is not required to use this community skill.

## Review and conflict recovery

```sh
scn review create --target "$TARGET_BRANCH" --description 'Fixes #506'
scn review show 12 --download-attachments /tmp/scion-review-12
scn review comments 12
# After authorized feedback fixes, narrow tests, commit/land and fix checkpoint:
scn review push 12
```

Reuse an existing review. `review show --json` exposes readiness/checks/verdicts; inspect the current head. `review update 12` asks the server to rebase onto the target and adds a revision; if this changes the tested revision, re-verify affected checks. A successful check does not override a missing review or merge authorization. Run `scn review land 12` only after authorization and gates pass.

On conflicts, read the command's exact recovery hint and `scn status`. Use `scn resolve` to list conflicts, edit and mark resolved paths, then continue the operation as its help instructs. Do not blindly choose `--ours`, `--theirs` or `--force`. `scn sync` updates the branch and rebases pending work; inspect local changes before using it.

For local mistakes, inspect `scn op log`; `scn undo` restores the state before the last working-copy operation and is itself logged. It **does not undo server publication**. Use an authorized `scn revert` for already-landed changes. `restore`, `clean`, `uncommit --discard` and operation restoration can discard work; do not use them to clear someone else's changes.
