# CSGClaw Configuration

English | [中文](config.zh.md)

`csgclaw serve` uses the local config file for server access, bootstrap templates and optional channels, and it auto-creates missing local state on first run. Agent LLM provider profiles are stored in agent state and managed from the Web UI.

## Worker data directory

`csgclaw worker` and `csgclaw serve` share `~/.csgclaw/state.json`. Each entry
in `agents.items` contains its own `runtime` and `model_config`. Only one
process can manage the directory at a time. An explicit deployment model
takes precedence over the saved selection in `agents.model_defaults`.

Persist the whole directory, including `agents/`, `codex-shared/`,
`session-bindings/` and `worker-history/`. The same Agent ID and external session
ID resolve to the same native conversation. Worker run receipts are separate
from message history. Keep enrollment credentials outside this directory.
`--config` selects the configuration file independently of the application home.

## Upgrading retired runtimes

Startup migrates stored OpenClaw and PicoClaw configuration before resolving templates or loading Agents.
Removed builtin template defaults fall back to the current Codex defaults, and obsolete bootstrap runtime/image keys are removed when the configuration is saved.
Existing custom template selections, supported runtimes, credentials and unrelated settings are preserved.

Old Agent records migrate to Codex with their identities, model configuration, resources and chat history intact.
Migrated Agents request running and are started by the configured-Agent startup pass when their profiles are complete.
Their existing workspace is retained and selected through `local_workspace_dir`, including user files and custom Skills.
Old sandbox handles, images, runtime-specific options and runtime-specific environment variables are removed from active Agent state.
When no Agent MCP snapshot exists, native MCP settings are imported with timeout units and workspace paths converted.
Existing explicit MCP selections take precedence.
Readable personal memory is imported into Codex only when no current Codex memory document exists.

Local templates are backed up and upgraded on disk; existing remote manifests and read-only registries are adapted on read.
New templates can use only `codex` or `dsh`.
Historical activity metadata is normalized while loading messages so tool records retain their activity semantics.

State and configuration rewrites create sibling `.csgclaw_backup_<date>_<index>` backups before saving.
A custom `--config` file outside the application data directory receives a sibling file backup.
Local registry backups use the same naming pattern beside the registry directory.
Unreadable container-generated plugin copies can be omitted from backups; user workspaces remain strict backup inputs.
Repeated startup does not rewrite completed on-disk migrations.

## Codex Execution Mode

Set `CSGCLAW_EXECUTION_MODE` on the CSGClaw server process before startup:

- `standard`: permits reading and modifying data with the runtime's available tools (default).
- `read_only`: permits conversation analysis and approved read-only tools; disables command execution and local filesystem access.

An unset or empty value uses `standard`. Invalid values fail server startup. This process-wide setting overrides stored Agent and template `execution_mode` values. The Web UI hides the execution mode selector. Restart the server after changing the environment variable.

```sh
CSGCLAW_EXECUTION_MODE=read_only csgclaw serve
```

### Model reasoning capabilities

Reasoning choices are derived from the selected model's capabilities and exposed in the provider catalog as `reasoning_efforts`.
The native Codex model catalog and Web UI use the same supported levels.
Codex models use verified, model-specific levels, including dated snapshots.
GPT-5.6 and GPT-6 Sol/Luna support `none`, `low`, `medium`, `high`, `xhigh` and `max`.
GPT-6 Astra and GPT-6.1 Sol support `low` through `max`, without `none` or `minimal`.
GPT-5.4 and GPT-5.5 support `none` through `xhigh`, without `minimal` or `max`.
Unknown Codex models expose model default only until their capabilities are verified.
Changing the selected model resets the reasoning choice to model default.
Stored or explicitly requested efforts are never silently converted to another level, and unsupported requests may fail upstream.

## Server Address

`listen_addr` is the address that the local HTTP server binds to.

`advertise_base_url` is the base URL that CSGClaw gives to manager and worker boxes so they can call back into the local HTTP server. When it is set, CSGClaw uses it as-is after trimming a trailing slash and does not try to infer a host IP. When it is empty, CSGClaw falls back to an inferred local IPv4 address plus the configured listen port.

Use `advertise_base_url` when external clients need a LAN address or a public tunnel URL.

When it is set, the Web UI login flow also uses it as the trusted public base for the auth callback and post-login return URL. Reverse proxies and sandbox gateways must route `<advertise_base_url>/api/v1/auth/callback` back to the CSGClaw server.


`access_token` protects authenticated API routes, including participant channel routes. When authentication is enabled, clients must send `Authorization: Bearer <access_token>`.

`no_auth` controls whether CSGClaw skips the bearer-token check. The default is `false`. Set it to `true` only for trusted local or development environments.

Agent memory is enabled by default in local Web, desktop, remote, and cloud deployments, without any additional configuration or provisioning metadata.
Memory uses the same instance authentication as chat and maps human requests to the default user ID, `user-admin`.
Proxy forwarding, the listen address, and the sandbox creation service do not determine whether memory is available.
Users can disable memory per Agent, and that choice survives restarts.
Only eligible private conversations are learned; group chats and Agent-identity requests remain excluded.
There is currently no separate public-Agent deployment flag; shared deployments also default to memory enabled.

Memory is stored in `~/.csgclaw/agents/<agent-id>/memory/<user-id>/`, containing `state.json` and the plain Markdown document `MEMORY.md`.
Instance-level memory state is stored in the `agent_memory` section of `~/.csgclaw/state.json` and is only updated on initialization or a deployment mode change.
Runtime recreation and switching preserve memory, while permanent Agent deletion removes it.
The memory page updates automatically while being viewed and pauses refreshes during editing to preserve the draft.
“Reset memory” deletes existing notes, including manual edits, and rebuilds them from private chat history after confirmation.
“Clear memory” immediately deletes notes and stops current memory learning after confirmation, while preserving chats and allowing future private turns to create new memories.
Use the Markdown editor to edit all three categories; uncategorized text is saved under confirmed facts.
History initialization scans all eligible private messages chronologically in bounded segments, accumulates learned entries, and saves the cursor with each segment so it can resume after a restart.
Long messages continue in subsequent segments rather than losing their trailing text.
Regular chat turns still trigger individual background memory decisions without batching.
Background memory extraction shares the streaming model gateway, provider authentication, and connection recovery used by Agent chat.

Native Codex and DSH memory files are not imported when switching to unified memory.
Eligible Agents rebuild personal memory from private chat history during initialization.
When memory is unavailable, existing sessions that never received unified memory retain their chat context.
Sessions previously bound to unified memory are detached before selecting a memory-free session.
Explicit template knowledge is saved separately under `agents/<agent-id>/memory/template.json` and adopted once by a new eligible user scope.
Resetting or clearing an initialized scope does not restore the template seed.
Forgetting a message excludes that source from future history scans and late learning updates, while preserving other queued messages and the initialization cursor.

`show_upgrade` controls whether the Web UI shows upgrade actions. The default is `true`; set it to `false` only when the deployment cannot self-upgrade, such as managed Kubernetes environments.

The server derives its active update channel from the running version. Plain versions such as `v0.5.0` use the `release` channel; prerelease, development, local, and otherwise non-plain versions use `beta`. A version-channel switch from the Web UI is a one-shot installation and is not persisted in `config.toml`.

String values in `config.toml` can reference environment variables with `${NAME}` or `$NAME`. CSGClaw expands them when loading the config and keeps the placeholder form when it later rewrites the same value. If an environment variable is not set, it expands to an empty string.

```toml
[server]
listen_addr = "0.0.0.0:${PORT}"
advertise_base_url = "http://${IP}:${PORT}"
access_token = "${ACCESS_TOKEN}"
no_auth = false
show_upgrade = true
```

## Model Provider Examples

OpenCSG AIGateway uses `auto` as the initial model choice when the gateway advertises it.
This applies to the built-in OpenCSG provider and custom providers whose base URL matches the configured OpenCSG gateway or a known public gateway URL.
The production and staging Portal gateway URLs are `https://opencsg.com/aigateway/v1` and `https://opencsg-stg.com/aigateway/v1`.
Other environments can set `CSGHUB_AIGATEWAY_BASE_URL` to identify their gateway.
An explicitly selected model remains selected; when `auto` is unavailable, CSGClaw uses the first available model.

Reply footers show [per-turn token consumption](token-usage.md); `auto` hides the model name.

### Local CSGHub-lite

```toml
[server]
listen_addr = "0.0.0.0:18080"
advertise_base_url = "http://127.0.0.1:18080"
access_token = "your_access_token"
no_auth = false
show_upgrade = true

[models]
default = "csghub-lite.Qwen/Qwen3-0.6B-GGUF"

[models.providers.csghub-lite]
base_url = "http://127.0.0.1:11435/v1"
api_key = "local"
models = ["Qwen/Qwen3-0.6B-GGUF"]

[bootstrap]
default_manager_template = "builtin.manager-codex"
default_worker_template = "builtin.codex-worker"

```

### Remote LLM API

```toml
[server]
listen_addr = "0.0.0.0:18080"
advertise_base_url = "http://127.0.0.1:18080"
access_token = "your_access_token"
no_auth = false
show_upgrade = true

[models]
default = "remote.gpt-5.4"

[models.providers.remote]
base_url = "https://api.openai.com/v1"
api_key = "sk-your-api-key"
models = ["gpt-5.4"]

[bootstrap]
default_manager_template = "builtin.manager-codex"
default_worker_template = "builtin.codex-worker"

```

### Image generation models

An Agent can select an optional image generation provider and model separately from its chat model in Profile.
The current integration uses the Codex Runtime's image tool in CSGClaw web conversations and reuses the selected provider's credentials.
Provider-declared `text-to-image` and `image-to-image` models are cached separately in `image_models`; known GPT Image models are recognized when task metadata is unavailable.
The model picker shows the provider-declared input modes cached in `image_metadata`. Refresh the provider connection to populate the labels for an existing catalog.
This cache is refreshed by connection checks and does not mean the current account or upstream adapter has passed a real generation request.
In a web conversation, attach one or more images and ask the Agent to edit them or use them as references. The configured model must support OpenAI-compatible multipart `POST /v1/images/edits` and return `b64_json` or a downloadable image URL in `data[0].url`. Text-only requests use `POST /v1/images/generations`. CSGClaw checks the provider catalog’s text-to-image and image-to-image capabilities before sending each request. An unclassified model in the image catalog is eligible for text-to-image. Reference editing requires a declared capability or a built-in GPT Image capability. After an HTTP 400 the Agent reports the error and ends the image request for that turn. To generate a new image after an unsuccessful reference edit, start a new turn and explicitly request a redraw.

### Video generation models

An Agent can select a video generation provider and model separately from its chat model. Provider-declared `text-to-video` and `image-to-video` models are cached in `video_models`.

Agents can select a speech recognition provider and model separately. The provider directory caches transcription models in `speech_models`, and Agent profiles store their selection in `speech_recognition`. In a direct conversation with a local Agent, the composer can record microphone audio and insert the returned transcript into the draft. The backend sends audio to the selected provider’s OpenAI-compatible `/audio/transcriptions` endpoint. Qwen3-ASR-Flash uses `input_audio` on `/chat/completions`.
The video adapter uses AIGateway's OpenAI-compatible asynchronous API: `POST /v1/videos` creates a task, `GET /v1/videos/{id}` reads its status, and `GET /v1/videos/{id}/content` downloads the result. For image-to-video, attach one image and ask the Agent to use it as the first frame. The adapter sends the reference image as multipart `input_reference` and falls back to JSON `input_reference.image_url` when the gateway explicitly rejects multipart references. The Codex Runtime exposes this through `csgclaw_generate_video`; completed videos are stored and delivered as conversation attachments.

Reference uploads support PNG, JPEG, and WebP, with a combined limit of 32 MiB per request. Image edits accept up to 16 images.

### Dynamic Codex or Claude Code profiles

```toml
[server]
listen_addr = "0.0.0.0:18080"
advertise_base_url = "http://127.0.0.1:18080"
access_token = "your_access_token"
no_auth = false
show_upgrade = true

[bootstrap]
default_manager_template = "builtin.manager-codex"
default_worker_template = "builtin.codex-worker"

```

Codex and Claude Code profiles are configured in agent state through the Web UI. CSGClaw starts an embedded CLIProxyAPI on a private localhost port at serve time, so static CLIProxy base URLs are not required.

Workers support the `codex` and `dsh` runtime kinds.
The Manager uses the bundled Codex CLI.
Select a worker runtime with `csgclaw agent create --runtime codex ...` or `--runtime dsh`.
The API accepts the same values when creating an agent.

Leave `[bootstrap].manager_image_override` empty to use the built-in default manager image. Set it only when you need to override that default.

Auth is also managed locally:

- Codex auth is imported from `~/.codex/auth.json` when available.
- Claude Code auth is probed from macOS Keychain when available, then falls back to OAuth.
- At server startup, Codex and Claude Code auth are imported or refreshed into the CSGClaw-managed CLIProxy auth directory using CLIProxy-compatible JSON.
- Manual login commands are `csgclaw model auth login codex` and `csgclaw model auth login claude-code`.
- `CSGCLAW_CLIPROXY_AUTH_DIR` overrides the CLIProxy auth directory; the default is `~/.csgclaw/auth`.
- `CSGCLAW_CLIPROXY_AUTO_LOGIN=0` disables automatic import/probing.
- `CSGCLAW_CLIPROXY_NO_BROWSER=1` prints OAuth URLs instead of opening a browser.
- `CSGCLAW_CLIPROXY_DISABLE_KEYCHAIN=1` disables Claude Keychain probing.

### Startup messages and gateway scheduling

The service can accept messages while Agents are starting.
Each conversation keeps its normal admission and cancellation rules and waits for its target Agent's startup attempt before checking readiness.
Agents are released independently, and messages do not start explicitly stopped Workers.
Cancellation and shutdown stop queued execution.
This queue lives in the running service.

A CSGClaw service shares model request queues by AI Gateway host, port and credentials.
Each group admits up to four active requests at least 100 milliseconds apart.
Streams hold their slots until completion, closure or cancellation.
Interactive work takes priority, favoring Agents with fewer active requests.
Titles and memory extraction share one background slot and regain normal priority after ten seconds in the queue.
Account-wide 429s pause every model in that group, while model limits pause only the affected model.
HTTP queue and retry delays share a 90-second budget subject to the caller's deadline.
WebSocket scheduling applies per response.create and idle sockets use no slots.
Separate service instances have separate queues.
The `engine.startup_wait` and `model.gateway_queue` timings show the two waits in diagnostics.

Diagnostic context and logs batch writes for up to 120 milliseconds, and timeline snapshots coalesce over 400 milliseconds.
Batch thresholds, diagnostic export and graceful shutdown expedite writes.
A hard process kill or power loss can lose the last unflushed diagnostic batch.
Message, interaction and final result persistence is unchanged.

### Shared Codex process

Each CSGClaw server starts one Codex app-server on demand.
Agents use separate conversation threads, so stopping an Agent leaves the shared process running.
Shells, browsers and MCP tools may still start child processes.
Use the shared runtime within a single trust boundary because it does not provide OS-level file or fault isolation.

Agent workspaces, configuration, skills and conversation bindings remain under `~/.csgclaw/agents/<agent-id>/.codex/`.
CSGClaw manages eligible private chat memory per Agent and user with native Codex memory generation and reuse disabled.
Use the Memory tab in the Agent profile to manage or disable long-term memory.

Shared runtime state lives under `~/.csgclaw/codex-shared/`.
On first access to a legacy thread, CSGClaw copies its rollout, preserves the source and records ownership in the Agent's `.codex/shared-threads/` directory.
Back up both the Agent and shared runtime directories together.
Before rolling back, back up the entire data directory because older versions cannot see new history in the shared store.

Use server management credentials with `GET /api/v1/server/codex/status` to inspect the PID, version, Agent count, heartbeat, last exit reason and restart count.
The process log is `~/.csgclaw/codex-shared/stderr.log`.
CSGClaw probes the RPC connection every 15 seconds with a five-second timeout and stops an unresponsive child after three consecutive failures.
Unexpected exits trigger restart after 1, 2, 4, 8, 16 and then 32 seconds, with backoff reset after one minute of stable uptime.
Interrupted work is never replayed automatically.
Review completed tool actions before continuing.

For complete Codex worker profiles, CSGClaw writes `~/.csgclaw/agents/<agent-name>/.codex/home/config.toml` with an OpenAI-compatible proxy provider and always sets `wire_api = "responses"` because the Codex CLI app-server path uses the Responses API.
When the profile supplies both the model name and base URL, CSGClaw removes inherited `model_providers` from the Agent's generated configuration before adding its managed proxy provider.
This also cleans existing Agent configuration when it is regenerated, preventing unused host providers from failing read-only mode's strict configuration checks while leaving the host Codex configuration unchanged.
The generated provider uses HTTP Responses rather than Responses WebSocket.
If the upstream provider reports the Responses endpoint as unsupported, or the embedded CLIProxy Codex/ClaudeCode Responses backend returns a 5xx for a text-only request, CSGClaw keeps the Codex-side Responses configuration and falls back to upstream chat completions behind the proxy.
Runtime validation probes the chat completions fallback when Responses is unsupported, so an invalid base URL cannot pass startup merely because `/responses` returned `404`.
When an in-use model provider's base URL, API key, or headers change, CSGClaw checks the new transport before saving it and preserves the previous working configuration if the check fails.
CSGClaw supplies the local proxy credential for the owning Agent when starting or resuming a thread.

When a worker uses the Codex runtime, CSGClaw launches the Codex CLI bundled next to the CSGClaw executable with `codex app-server --listen stdio://`. It does not use `PATH`, `CSGCLAW_CODEX_PATH`, or `CSGCLAW_CODEX_ACP_PATH`; reinstall CSGClaw if that bundled executable is missing.

## Runtime deployment and retired sandbox settings

Codex and DSH Agents execute as local processes in the environment running CSGClaw.
Docker and BoxLite are not required, and the application no longer exposes an Agent sandbox switch or sandbox provider settings.
Codex execution modes and Electron's security sandbox are separate security controls and remain enabled according to their existing policies.

Startup removes the obsolete `[sandbox]` section, including `provider`, `storage_path`, `docker_cli_path`, `home_dir_name`, and `debian_registries_override`.
When old OpenClaw/PicoClaw Agents still need migration, the original provider settings are retained temporarily under `[migrations.retired_claws.sandbox]` for retry.
This private migration input is removed after the Agent conversion succeeds.
Migration failures log warnings and do not prevent CSGClaw or supported local Agents from starting.
Completed migrations are not repeated and incomplete backups are not retained.

An old `[sandbox].provider = "csghub"` also selected platform behavior unrelated to container execution.
Upgrade preserves that behavior as a deployment setting:

```toml
[server]
deployment_mode = "csghub"
```

This field is for CSGHub deployments, has no sandbox provider selection, and is omitted for ordinary local installations.
Explicit deployment settings take precedence over the old provider value.
Existing Agent identities, model settings, workspaces, memory, Skills and conversation history are retained.
Native runtime handles are preserved when obsolete `sandbox_enabled` metadata is removed.

## Hub Configuration

CSGClaw reads templates from the built-in, local, and official registries. Only built-in and local registries are configurable in `config.toml`; the official remote registry is managed by the application.

When `[hub]` is omitted, CSGClaw enables `builtin` (read-only), `local` (writable publish target at `~/.csgclaw/hub`), and the application-managed `official` remote. The official registry uses the sign-in site for its Hub API. Production uses `https://opencsg.com` and staging uses `https://opencsg-stg.com`.

```toml
[hub]
default_registry = "builtin"
default_publish_registry = "local"
[[hub.registries]]
name = "builtin"
kind = "builtin"
enabled = true

[[hub.registries]]
name = "local"
kind = "local"
path = "~/.csgclaw/hub"
enabled = true
```

Field behavior:

- `default_registry` selects the default source registry when a command needs one registry context.
- `default_publish_registry` selects the default publish target when a command does not pass a registry explicitly.
- `name` is the registry identifier used by CLI and API flows.
- `kind` is `builtin` or `local` in `config.toml`.
- `path` is used by `local` registries.
- `enabled` controls whether the registry participates in hub operations. If omitted, it defaults to `true`.

The built-in registry is read-only; `local` is the configurable writable target. The Web UI publishes to the application-managed `official` registry for the currently signed-in OpenCSG site and disables that flow when no OpenCSG account is signed in. Remote entries in `[[hub.registries]]` are ignored and removed the next time CSGClaw saves `config.toml`.

In a managed sandbox, CSGClaw uses the Hub API URL supplied by the server in `CSGHUB_API_BASE_URL`. The public site in `CSGHUB_BASE_URL` can have a different address. When enabled, the egress proxy replaces the `CSGHUB_USER_TOKEN` placeholder on requests to configured hosts. Interactive logins use the selected site and its access token. Without a login or a configured Hub API URL, CSGClaw uses the production registry. `TEMPLATE_ID` should contain the template repository path in `<namespace>/<name>` form.

The old template Hub URL `https://csgclaw.opencsg.com` and custom remote registry URLs in `config.toml` are no longer used. The official registry follows the login environment.

## Skill registry configuration

`csgclaw skill` uses two skill registries by default:

- **opencsg** (primary): `https://claw.opencsg.com`
- **clawhub** (official): `https://clawhub.ai`

`skill search` queries opencsg first and returns immediately when there are hits; it only queries clawhub.ai when opencsg returns no results.

Use `--registry opencsg` or `--registry clawhub` on `get` / `install` to target one registry. Omit it to try opencsg first, then clawhub.

The Web UI requests the remote Skill catalog through the local CSGClaw Server, which uses the same Hub API as the official template registry. The CLI `csgclaw skill` registry uses `https://claw.opencsg.com` for both production and staging logins.

Supported registry APIs:

- `GET /api/v1/search` — `csgclaw skill search`
- `GET /api/v1/skills/:slug` — `csgclaw skill get` (includes `versions[]` on OpenCSG)
- `GET /api/v1/skills/:slug/versions` — `csgclaw skill versions` (paginated on clawhub.ai; OpenCSG falls back to `versions[]` on get)
- `GET /api/v1/skills/:slug/versions/:version` — `csgclaw skill get --version`
- `GET /api/v1/download/:slug` or `GET /api/v1/download?slug=` — install download

Browse skills with `search`; there is no catalog list endpoint on the current registry.

```toml
[skill]
base_url = "https://claw.opencsg.com"
official_base_url = "https://clawhub.ai"
token = "${SKILL_TOKEN}"
non_suspicious_only = true
```

- `base_url` is the primary (opencsg) registry. You can also set `SKILL_BASE_URL` (legacy: `CLAWHUB_BASE_URL`).
- `official_base_url` is the secondary (clawhub.ai) registry. Defaults to `https://clawhub.ai`. Set to `""` to disable dual-registry search. Override with `SKILL_OFFICIAL_BASE_URL` (legacy: `CLAWHUB_OFFICIAL_BASE_URL`).
- `token` is optional for read-only commands and required for future publish flows. You can also set `SKILL_TOKEN` (legacy: `CLAWHUB_TOKEN`).
- The legacy `[clawhub]` section is still read for backward compatibility.
- `non_suspicious_only` defaults to `true` when omitted.

## Channel Configuration

Channel integration is optional. CSGClaw works with the built-in Web UI by default, and you only need channel config when you want to connect external messaging platforms such as Feishu.

Keep `config.toml` focused on shared server, model and bootstrap settings. Feishu credentials live on Feishu participants in `~/.csgclaw/im/participants.json` and are written with `csgclaw-cli participant bind`; legacy `[channels.feishu]` blocks and `channels/feishu.toml` are not read by the participant-backed flow.

For detailed field definitions and examples, see [Feishu Channel Configuration](channel/feishu.md).

When `[bootstrap].default_worker_template` is omitted or empty, the default Worker template is `builtin.codex-worker`. Explicit template settings remain unchanged.
