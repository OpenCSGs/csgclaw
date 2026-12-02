# Setup and surfaces

## Client and identity

Check `scn --version` first. Official installation instructions: [English](https://scion.opencsg.com/OpenCSG/scion/tree/main/docs/guide/install-client.md) · [中文](https://scion.opencsg.com/OpenCSG/scion/tree/main/docs/guide/install-client.zh-CN.md).

On macOS/Linux, download and inspect the installer before executing it when installation is in scope:

```sh
curl -fsSL https://scion.opencsg.com/install-client.sh -o /tmp/scn-install-client.sh
sh /tmp/scn-install-client.sh
```

It installs the client to `~/.local/bin`; follow its PATH instructions. Windows users should follow the official PowerShell guide. This skill's shell examples use POSIX shell syntax; Python validation also works without a shell.

Use `scn login --help` for interactive login, then `scn --endpoint https://scion.example.com whoami`. For automation, supply `SCION_TOKEN` through the process environment or a secret manager. Do not print it, put it in a tracked file or copy someone else's saved credentials. `SCION_TOKEN` takes precedence over saved credentials.

When a human explicitly delegates agent access, `scn agent create --help` describes independent agent identities scoped to existing repositories, actions, optional refs and a lifetime. Provisioning identities is a separate administrative action. Claims need write access; publication needs permission on the task branch. Branch rules and the creator's permissions still apply. A display name passed to `--agent` is not a separate security identity.

## Select the repository

```sh
# Remote inspection needs no checkout. Replace the example URL.
scn --repo https://scion.example.com/org/app --json issue ready
scn --json repo info https://scion.example.com/org/app

# Native checkout when local builds/edits are needed.
scn clone https://scion.example.com/org/app app
scn -C app status
```

`repo info` requires its positional repository argument even when `--repo` is set. `--hub` / `SCION_HUB` selects a separate Hub when necessary; an ordinary combined HTTPS deployment uses the server address. Do not guess that production uses the development ports.

## Repository MCP

MCP is an alternative for server-side reads, edits, issues and reviews without a checkout. Use it only if the client has a connected CSGScion tool surface; otherwise use `scn`. Discover the live tool schema rather than inventing arguments.

- Account endpoint: `https://HOST/mcp` (`repo_list`, `repo_create`, organization operations).
- Repository endpoint: `https://HOST/mcp/ORG/REPO` (code, issues, reviews and CI).
- Authentication is the caller's CSGScion credential or the client's supported OAuth flow. Tool calls keep the caller's permissions and branch protections.
- Claim equivalents: `issue_claim`, `issue_claim_next`, `issue_claim_heartbeat`, `issue_claim_submit`, `issue_claim_resume`, `issue_claim_release`, `issue_claim_complete`, `issue_claim_release_submission`.
- Code equivalents: `read_file`, `list_dir`, `grep`, `log`, `diff`, `commit`, `edit_file`, `land`, `review_create`, `review_push`, `review_get`. Check defaults: `edit_file` can land immediately; explicitly select a task branch and publication behavior before mutations.
- Local builds, working-copy operations, and `scn ci run --attest` remain CLI operations. MCP `ci_run` submits remote CI; it does not run local jobs or create local attestations.

Official [agent guide](https://scion.opencsg.com/OpenCSG/scion/tree/main/docs/guide/agents.md) and [中文](https://scion.opencsg.com/OpenCSG/scion/tree/main/docs/guide/agents.zh-CN.md) describe the full surfaces. If the host runs a different release, live help/schema wins over examples here.
