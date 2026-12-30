# Connectors

English | [中文](apps.zh.md)

The UI calls these resources **Connectors**; Plugin packaging, CLI commands, and existing API paths remain unchanged.

Manage DingTalk, WeCom, Tencent Meeting, GitHub, GitLab, Feishu, Kling AI and CSGScion in **Resources > Connectors**. Configure llm-wiki through the knowledge picker.

CSGScion connects through the production OpenCSG OAuth authorization-code flow with S256 PKCE. The connector verifies the callback and OpenCSG identity, exchanges the access token with Scion, and stores the Scion-issued credential independently of the workspace login. The temporary OpenCSG grant is revoked after the exchange. Scion must accept the OpenCSG OAuth access token for `ExchangeToken`.
Each resource has a unique name, service address, and protected credentials or credential references.
MCP resources support multiple instances. Each office CLI below uses one global account.

## Office and development connectors

Choose **Add connector**. The first connection downloads the platform archive and verifies its SHA-256 and CLI version before authorization. Only definitions and instructions ship with the application. GitHub also supports remote MCP through advanced setup.

| Upstream | Sign-in | First read |
| --- | --- | --- |
| [DingTalk](https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli) | dws 1.0.73 device flow, subject to organization policy | Today's events |
| [WeCom](https://github.com/WecomTeam/wecom-cli) | wecom-cli 1.3.6 bot QR pairing | Accessible bot conversations |
| [Tencent Meeting](https://github.com/TencentCloud/tencentmeeting-cli) | tmeet 1.1.5 browser authorization | Upcoming meetings |
| [GitHub](https://github.com/cli/cli) | gh 2.92.0 OAuth device flow | Recent pull requests |

Bind the resource to each intended agent. All bindings share upstream permissions, so restrict access at the provider. WeCom bot access is independent of chat channels. Disconnecting clears local bot credentials. Revoke remote access separately in WeCom. Tencent Meeting uses the official CLI credential store, which may share keychain entries with standalone tmeet under the same OS account.

Select **Sign in with GitHub**, copy the one-time code and choose **Authorize on GitHub**. Enter the code on GitHub and return to the dialog for automatic status checks. The code is available only during authorization. GitHub CLI requests `repo`, `read:org` and `gist`. It uses a dedicated config directory but may share the system credential store with local gh. If the store is unavailable, gh can write the token to hosts.yml in the private resource directory. Disconnecting removes that file. Revoking GitHub CLI in GitHub application settings can affect other gh sessions.

Existing PAT resources continue to use remote MCP. For repository-specific permissions, choose **Advanced setup (personal access token)** with `https://api.githubcopilot.com/mcp/`. OAuth and PAT resources have separate agent bindings. CLI manifests can reference the fallback MCP configuration through `manual_mcp`.

All four CLIs support macOS and Linux on amd64 and arm64, and Windows amd64. DingTalk and GitHub also support Windows arm64. If installation fails, look for `CLI connector operation failed` by `installation_id`, `stage` and `code`. Do not copy login links or command output into reports.

## Publishing another preset

1. Screen marketplace candidates for ownership, license, auth, actions and platform coverage. Prefer official MCP servers or CLIs. Treat workflow nodes as action references.
2. Declare metadata and `interface.websiteURL` in `internal/apps/builtin/<id>/plugin.json`. Set top-level `"pinned": true` when the connector should stay visible by default in the application connector grid: before installation its card is appended after existing application connector cards in catalog order, and an installed resource replaces it without a duplicate. CLI connectors remain visible in their normal position without this flag. Reference a single-server `mcp.json` or a `cli.json` with HTTPS URLs and SHA-256 per platform. Set a release's optional `binary` basename when the archived executable has a different name.
3. Use `${CONFIG_DIR}` for CLI state, restrict authorization domains and verify signed-in and signed-out responses. Prefer `un_auth`. A CLI without logout may instead specify `logout_file`, a single filename within its resource configuration directory.
4. Localize the catalog, add the connector icon to the frontend `AppIcon` mapping and localized names/descriptions to `appName`/`appDescription`, and test discovery, installation, sign-in, agent binding, read-only invocation, failure recovery and disconnect. Review checksums and command compatibility on upgrades. Saved resources retain version snapshots.

## Add and bind

Fill in the resource settings, choose **Test connection** to validate the current draft, and choose **Save configuration** when ready, then open an Agent's **Connectors** tab and choose **Add from resources**.
Agent bindings store a resource reference and their own enabled/disconnected intent, never copied credentials.
Each binding has an isolated MCP session, private stdio directories, and Agent-scoped tool names.
Updating a resource revokes the previous tools and reconnects its enabled, previously connected bindings.
Explicitly disconnected or disabled bindings remain inactive.
Global disable stops every binding; Agent disable affects only that Agent.
Removing a binding or deleting an Agent keeps the global resource and other Agent bindings.
Deleting a global resource shows the affected Agents and removes all of its bindings.

Feishu connectors own their App ID and App Secret independently of all Agent channels.
Every bound Agent uses the global connector identity; channel edits do not change connector credentials.
Testing uses the current draft and unchanged saved credentials without storing draft settings or credentials.
GitLab tests verify a supplied PAT with the instance's `/api/v4/user` before checking MCP connectivity and tool discovery.
The save API validates the candidate credentials, MCP initialization, and tool discovery before persisting new connection settings.
A failed validation keeps the existing resource and its live bindings unchanged; disabling or removing a resource remains possible when the upstream is unavailable.
Concurrent changes invalidate the checked draft and require a retry.
The connector form ends with a tool list that is collapsed by default.
Testing refreshes it for the current draft; changing the draft hides the previous list until retested.
App resources connect to existing HTTP or stdio MCP services; CSGClaw does not deploy them.
The generic MCP form does not support browser OAuth2. CLI connectors can use provider-managed browser or QR authorization.
Existing local installations are converted once to global resources and bindings, preserving binding IDs, connection intent, and tool names.

## Access

App management opens directly like the existing CSGClaw personal-assistant UI, without a service-token login.
Codex and DSH both access connectors through Agent MCP. After the connector catalog changes, DSH restarts its ACP process when idle, or refreshes before the next turn, and resumes sessions in the same directory. File publish and upload tools that require native Codex turn IDs remain available only to Codex; DSH keeps its own file-delivery tools.
GitLab, Feishu, and knowledge-base credentials are still configured separately in each App.
Agent MCP endpoints continue to validate automatically provisioned Agent-scoped tokens.
The App CLI requires no additional login; set `CSGCLAW_BASE_URL` to select the service address.
Existing protected APIs retain their service-token checks; `server.no_auth` is not a Web UI login switch.

## OpenCSG platform authentication

All HTTP Apps, including GitLab, Feishu, and llm-wiki, support a shared OpenCSG platform credential source.
New OpenCSG HTTPS endpoints default to Use current OpenCSG login, reading the latest credential on every request without copying it into the App.
Explicit manual selections and supplied manual Bearer tokens are preserved.
Custom business headers such as `PRIVATE-TOKEN` or `X-API-Key` remain independent of the platform `Authorization` header; using `Authorization` for both is rejected.
External and local URLs and stdio processes do not receive the OpenCSG login automatically.
Credentials are restricted to matching OpenCSG HTTPS environments; they are not sent across production/staging or to external domains.
Manual platform tokens remain supported, with explicit expiry messages and a linkable choice to use the current login.
Logout requires reauthorization; login refreshes opted-in connections while preserving explicit disconnects and disabled Apps.
Connection errors distinguish platform 401/403, missing login, environment mismatch, Feishu token issuance, missing endpoints, and unavailable/sleeping backends, with the HTTP status retained.
## Existing HTTP Feishu resources

For HTTP Feishu connectors, enter the MCP URL and the connector's own App ID/App Secret.
The Connector reuses Feishu token issuance with a private per-connection cache and refreshes the tenant token on demand before expiry.
MCP requests receive `lark-access-token` and `X-Lark-Token-Type: tenant_access_token` automatically, while the platform credential uses `Authorization: Bearer ...`.
Users do not need to enter header names or temporary Feishu tokens, and App Secrets are never sent to the passthrough MCP server.
Only an explicit `lark_token_invalid` rejection triggers one refresh and retry; scope failures, network failures, and other business errors are not retried automatically.
A repeated rejection marks the connection as requiring authorization.
Connector credential changes replace its connections and token caches; disconnect, disable, and removal retain their existing lifecycle behavior.
Local stdio MCP services continue receiving application credentials through environment variables.
User access tokens require user authorization; automatic browser OAuth remains unsupported, while existing UATs can still be configured manually with Bearer/custom-header authentication.

## Selecting an App in conversation

Users can ask for work such as “list GitLab issues” without naming an App installation.
The Agent uses the only matching connected App directly.
With multiple matches, it uses an explicit account, resource URL, project identifier, or established choice in the current task when that uniquely identifies an installation; otherwise it asks the user to choose from the matching App names.
When no matching App is usable, it guides the user to add or reconnect one.
Tool descriptions include the owning App name and service type, and renaming an App refreshes its tool catalog.

## CLI

Both `csgclaw` and `csgclaw-cli` provide the following commands:

```sh
csgclaw app catalog
csgclaw app list --global
csgclaw app add --global --file resource.json
csgclaw app update --global --id RESOURCE_ID --file changes.json
csgclaw app list --agent agent-dev
csgclaw app get --agent agent-dev --id INSTALLATION_ID
csgclaw app probe --agent agent-dev --file probe.json
csgclaw app add --agent agent-dev --file request.json
csgclaw app update --agent agent-dev --id INSTALLATION_ID --file changes.json
csgclaw app connect --agent agent-dev --id INSTALLATION_ID
csgclaw app disconnect --agent agent-dev --id INSTALLATION_ID
csgclaw app remove --agent agent-dev --id INSTALLATION_ID
```

`add`, `update`, and `probe` read a JSON request from `--file`; use `--file -` for standard input.
There are no command-line flags for App credentials.
Keep credential files private, for example with permission `0600`, and exclude them from source control.
The CLI prints the API's redacted result and does not echo the request file or its credentials.
Use the global `--output json` flag before `app` for complete response fields.

Example `resource.json` for creating a global App:

```json
{
  "app_id": "gitlab",
  "name": "Work GitLab",
  "config": {
    "transport": "http",
    "url": "https://mcp.example.com/mcp",
    "auth_mode": "bearer"
  },
  "credentials": {"token": "<upstream-service-token>"},
  "connect": false
}
```

For `probe`, omit `name` and `connect`; only `app_id`, `config`, `credentials`, and an optional `installation_id` are accepted.
For `update`, provide the fields to change, such as `{"enabled":false}`; omit `app_id` and `connect`.
Agent add requests use `{"resource_id":"RESOURCE_ID","connect":true}`; Agent updates only accept `enabled`.
An unsuccessful connection keeps the binding with a diagnostic status so it can be repaired.
Inside an Agent runtime, the CLI permits catalog/list/get and supplies an App settings link for the user; connection and credential changes are made in App settings.

## API and runtime behavior

| Endpoint | Purpose |
|---|---|
| `GET /api/v1/connectors/catalog` | Built-in definitions |
| `GET /api/v1/connectors/catalog/{app_id}` | Definition and connection defaults |
| `GET/POST /api/v1/connectors/resources` | List or create global resources |
| `GET/PATCH/DELETE /api/v1/connectors/resources/{resource_id}` | Manage a resource and inspect affected Agents |
| `POST /api/v1/connectors/resources:probe` | Test a resource using explicit credentials |
| `GET/POST /api/v1/agents/{agent_id}/connectors` | List or add resource bindings |
| `GET/PATCH/DELETE /api/v1/agents/{agent_id}/connectors/{installation_id}` | Read, enable/disable, or remove one binding |
| `POST /api/v1/agents/{agent_id}/connectors:probe` | Test with the Agent's resolved identity |
| `POST .../{installation_id}/connect` or `/disconnect` | Connect or disconnect one binding |

Codex accesses App tools through the Agent's managed `/api/v1/agents/{agent_id}/mcp` endpoint.
The managed CSGClaw MCP endpoint is required: Codex waits for its tool catalog during startup and refresh before admitting a turn.
A slow refresh must not make connected connectors appear unavailable through an incomplete optional-server catalog.
Existing manually configured MCP servers continue to work independently; App-owned rows link to App settings.
Disabling, disconnecting, or removing an App immediately blocks subsequent calls, including names retained by an old session.
Read-only Agents receive and can call only tools annotated as read-only.
Tool search belongs to Codex; requests containing tool definitions or tool history cannot silently fall back to text-only Chat Completions.

## Connector packages

Built-in connectors and `Options.Packages` use the same directory loader. The optional
`fs.FS` contains one directory per connector. This is the integration boundary for
package import; the Web UI currently has no package upload action. Existing manual
MCP JSON configuration remains available independently.

```text
example/
  plugin.json
  mcp.json                 # kind=mcp
  cli.json                 # kind=cli
  skills/example/SKILL.md  # optional
```

Each package selects one kind. `plugin.json` contains a stable `name`, package
`version`, display metadata, `kind`, and a relative `mcp` or `cli` reference. An
optional `skills` string references a directory of named Skills. For example:

```json
{
  "name": "example",
  "version": "1.0.0",
  "kind": "mcp",
  "mcp": "./mcp.json",
  "skills": "./skills",
  "interface": { "displayName": "Example" }
}
```

`mcp.json` declares one server using the existing connector configuration fields:

```json
{
  "mcpServers": {
    "example": {
      "transport": "http",
      "url": "https://example.com/mcp",
      "auth_mode": "bearer"
    }
  }
}
```

Users configure credentials on the global resource. Package defaults supply the
endpoint, transport, command, arguments, and credential field names; actual secrets
must not be embedded in the package. Each stdio binding keeps independent `HOME`,
`PLUGIN_DATA`, and `PLUGIN_ROOT` directories. Legacy `plugin.json` + `apps.json`
service references remain readable, and saved resource configurations are retained.

`cli.json` contains the native executable distribution and command arguments:

- `install.version`, `install.executable`, and `install.version_args` identify and
  verify the program. `install.releases` maps `GOOS-GOARCH` to HTTPS `url`, optional
  HTTPS `fallback_urls`, and `sha256`. Candidate URLs are tried in order under a
  shared download budget; every archive must match the pinned checksum.
  Distributions are tar.gz archives on Unix and ZIP archives on Windows.
- `environment` supplies the CLI environment. `${CONFIG_DIR}` resolves to the
  resource's private directory. The CLI owns its credential storage.
- `init`, `auth`, `un_auth`, and optional `disconnect` contain command steps.
  A single argument array remains valid, for example `"auth": ["auth", "login"]`.
  Multiple steps use objects with `args` and an optional progress `stage`.
  Connection executes `init`, then `auth`, then `status`. Logout executes `un_auth`;
  disconnect also executes `disconnect`. Commands run directly using the installed
  executable. The CLI owns configuration and credential changes.
- A step's `accept_error_json` accepts explicitly matched nonzero-exit JSON responses, such as an already absent configuration during cleanup. Cancellation and other errors remain failures.
- A step's `when` or `unless` contains read-only `args` and `match_json` conditions.
  Checks use JSON pointers: fields in one object must all match; multiple objects
  are alternatives. `unavailable_json` identifies an expected nonzero response
  for an unconfigured CLI. Other command failures stop the operation.
- `status` is a read-only argument array. `status_match_json` uses the same JSON
  conditions; `status_match` supports text regular expressions. Optional
  `status_unavailable_json` recognizes an unconfigured CLI. Status checks never
  invoke authorization. `status_fields` selects the JSON fields exposed in the
  resource response; other output is not persisted or returned.
- `authorization_domains` lists the HTTPS domains allowed in authorization links.
  A step's optional `authorization_url_pattern` further identifies user-facing verification URLs before rewriting them.
  Diagnostic API URLs that do not match this pattern are ignored.
  A step can set `url_rewrite.path`, string `query` values, and `gzip_query` JSON
  values encoded as gzip plus unpadded base64url. Existing query parameters remain.
- A `device_flow` step declares JSON pointers for `code_field`, `url_field`, and
  `expires_in_field`, then runs `poll_args` with `${DEVICE_CODE}`. A private pending
  device code survives restart until expiry. Its fingerprint includes the command
  and requested scopes. `accept_error_json` can recognize a documented successful
  authorization event accompanying a nonzero exit; subsequent verification steps
  still run. Cancellation stops the active command process group.
  Only the validated JSON verification URL is published during device authorization and polling.
- `requested_scopes` supplies `${REQUESTED_SCOPES}` in command arguments and the
  permission list shown in the dialog. A step's `match_json` requires a successful
  command's output to satisfy the declared condition.
- `exclude_environment` contains glob patterns for inherited variables to remove.
  Explicit `environment` values are applied afterwards.
- Skills can be packaged using `plugin.json.skills`, or downloaded using
  `install.skills` with a `url`, optional `fallback_urls`, `sha256`, `version`, and
  optional name `prefix`.
  The Skills tar.gz archive contains `<root>/skills/<name>/SKILL.md`.

For example, a command can reuse an existing authorization:

```json
{
  "args": ["auth", "login"],
  "unless": {
    "args": ["auth", "status", "--json"],
    "match_json": [{"/loggedIn": true}]
  }
}
```

The [Feishu package](../../internal/apps/builtin/feishu/cli.json) declares its
installation, application registration, personal device authorization, identity
policy, status checks, logout, and configuration removal through these fields.
`LARKSUITE_CLI_CONFIG_DIR` remains in its `environment` configuration. Both Codex
and DSH receive the generic CLI runtime extension. Failed or cancelled commands
are followed by a status check, preserving completed CLI changes and reporting
actual authorization. Historical channel migration retains its import support.
Cancellation completes worker updates for committed authorization state and honors
each worker's current desired state. If migration or cleanup fails, the dialog
keeps Disconnect available. Disconnect stops every affected legacy worker, removes
CLI authorization, runtime configuration, and managed Skills, and clears migration
recovery data. Resource IDs, bindings, and worker enablement are retained. Running
workers resume without the connector; stopped workers stay stopped. Cleanup failures
remain retryable through Disconnect and block reconnection until cleanup succeeds.
An interrupted disconnect resumes on startup without importing old credentials.
After success, Connect starts a fresh authorization and configures enabled bindings.
The supported CLI actions are `connect`, `login`, `logout`, `disconnect`, and `check`.
The catalog's version is the connector package version; `package_version` on a CLI
resource reports the installed executable version.

Both kinds apply Skills through the same worker lifecycle and ownership checks.
Disabling or removing a binding removes its unchanged managed Skills; edited or
user-owned files retain the existing protection rules. CLI resources supply separate
runtime extensions, so changing one connector does not remove another connector's
configuration. CLI execution supports Codex and DSH host runtimes.

## Installation defaults and settings

New App forms read non-secret connection defaults from the catalog's `config_schema.properties.*.default` values.
GitLab prefills `https://u-agentichub-gitlab-mcp-1qq.public.opencsg.com/mcp`. Feishu uses its CLI authorization dialog.
Each uses the matching OpenCSG login environment.
llm-wiki currently prefills the local test service at `http://127.0.0.1:19093/mcp`; the address can be replaced manually or filled by the knowledge-base picker.
Loopback addresses refer to the machine running CSGClaw.
Credentials are never included in catalog defaults, and existing installations keep their saved settings.
The form separates service connection, MCP service authentication, and Feishu application identity; timeouts and extra headers/environment values remain under advanced settings.

The chat composer keeps attachment upload only; legacy GitHub/GitLab connector controls and their frontend OAuth polling are removed.
