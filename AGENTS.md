# CSGCLAW KNOWLEDGE BASE

## Communication

- Reply in the user's language unless asked otherwise.
- Keep responses concise and task-focused.

## Overview

CSGClaw is a Go-based local multi-agent platform.
The `csgclaw` CLI bootstraps config, starts the local HTTP server and Web UI, and manages agents, rooms, and users.
Codex and DSH run as local processes; retired container providers are retained only for migration.

## Structure

```text
cmd/csgclaw/            CLI entrypoint
cli/                    command flows and user-facing output
internal/agentengine/   agent runtime, storage, BoxLite wiring
internal/config/        config defaults, load/save
internal/api/           HTTP handlers and router
internal/im/            IM service and channel integration
internal/server/        HTTP server and UI wiring
web/packages/app/       Web UI development source and Vite project
web/packages/csgclaw-ui/ shared UI component package
web/static-dist/        generated Web UI assets for Go embed; run make build-web
```

## Commands

See [docs/tech/build.md](docs/tech/build.md) or [docs/tech/build.zh.md](docs/tech/build.zh.md) for Makefile targets, native runtime bundling, and companion CLI packaging.

```bash
make                    # default build (no docker images)
make build-all          # alias of the default build
make fmt
make test
make run
make onboard
go test ./...
go test ./cli ./internal/config
make package
make release
```

## Rules

- Keep `cmd/` thin; put command behavior in `cli/` and domain logic in `internal/`.
- Prefer existing patterns and the standard library before adding dependencies.
- Format with `make fmt`.
- Add or update tests when changing CLI, config, API, or runtime behavior.
- For every frontend surface, follow [web/DESIGN.md](web/DESIGN.md). Before coding, identify affected tasks and consumers, then check public controls and semantic tokens. Before review, run applicable checks and report exceptions and browser evidence.
- Before changing the Vite web app, read and follow `docs/tech/web/development.md`; it owns frontend structure, source layout, components, styling, state/data flow, accessibility, assets, and verification. This includes changes under `web/packages/app/src`, frontend tests, package/config files, CSS/Tailwind/tokens, public asset paths, routes, i18n text, and generated `web/static-dist` handling.
- For user-visible frontend changes, also read and follow `docs/tech/web/interaction-design.md` for layout adaptation, icon/copy consistency, localization, field behavior, feedback, and browser verification.
- Do not change BoxLite sandbox integration or packaging paths unless the task is about sandbox/runtime integration.
- When changing config fields or defaults, update loader, saver, onboard flow, tests, and docs together.
- Never hardcode or print real secrets; startup and logs must keep tokens redacted.

## Git And PRs

- In this repository, use `scn` as the default interface for repository and change operations. Prefer `scn status`, `scn diff`, `scn log`, `scn commit`, `scn sync`, `scn land`, `scn issue`, and `scn review`; do not use `git` for these operations unless the user explicitly requests it or `scn` lacks the needed capability.
- Before editing, record the existing `scn status` and compare against it when reporting changes. Do not describe pre-existing pending commits or changes as work made for the current task.
- Use Conventional Commits for commit messages and PR titles.
- Codex-generated commit messages must use the `.github/workflows/pr-message.yml` title format: `<type>[optional scope][optional !]: <description>` with an allowed lower-case type such as `feat`, `fix`, `docs`, `test`, `ci`, or `chore`.
- Keep PR bodies compatible with `.github/workflows/pr-message.yml`: use concise GitHub Markdown, and do not include `Co-authored-by:` trailers or unresolved conflict markers.
- Keep PR bodies short and focused on summary, validation, impact, related issues, and notes.
- Check PR CI before requesting review or merge.

## Verification

- Use targeted tests first for local changes.
- Run `go test ./...` for shared or cross-package changes.
- Run `make` when touching build, CGO, linker flags, or packaging.
- When testing or debugging `csgclaw serve` and a browser page is unnecessary, launch with `--no-browser` to avoid stealing focus or opening extra tabs.
- If you skip verification, say so clearly.

## References

- `README.md`
- `docs/tech/build.md`
- `docs/tech/build.zh.md`
- `docs/tech/web/development.md`
- `Makefile`
- `.github/workflows/release.yml`
