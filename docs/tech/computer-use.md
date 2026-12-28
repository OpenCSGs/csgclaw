# Computer Use

The desktop is never shared by default, and no key has to be generated or injected. Either open the chat toolbar, choose **Computer Use**, select a scope and confirm sharing, or let an Agent ask for access during a task and confirm the request card in the chat. When the operator shares the whole desktop from the toolbar without a pending request, Agents with write access in that chat can use the platform MCP `computer_use` tool to take screenshots, drive the mouse and keyboard, use the system window-switcher shortcut, and read or write the text clipboard.

When the capability is available, the platform registers `computer_use` automatically for every non read-only Agent; there is nothing to configure per Agent. To take the capability away from one Agent, switch off **Computer Use** in that Agent's **Tools** settings. The opt-out is stored per Agent: the tool is neither registered nor allowed afterwards, and turning it back on restores automatic registration.

The chat toolbar shows the shared app or desktop, warns in the last minute of inactivity and lets you stop sharing. Open the sharing indicator to see the latest agent screenshot, any action in progress and the last three action results. Screenshots may contain sensitive text. Share just the target window when possible.

Closing the panel leaves sharing active. Each successful tool operation resets the 10-minute idle timeout. Watching the preview does not reset it. **Stop sharing** ends the current grant and blocks the stopped turn from reopening it. Coordinate actions must reference the newest screenshot revision observed by the caller. Agents that capture the same unchanged image can use the same revision. The revision expires when the picture changes or an input is sent.

The first version exposes one desktop per CSGClaw instance and shares it with one chat at a time. Use it on a personal instance or in an isolated container, and share it only with Agents you trust. Cloud deployments reach the Web UI over HTTPS; operator requests are checked against the signed-in user and room membership. Stopping a share revokes access, while desktop applications and the clipboard keep running in the signed-in session.

When several calls from the same Agent share a card, approval binds sharing to all identifiable turns still waiting. Sharing ends when the last bound turn completes, stops or its lease expires. With no pending request, a toolbar share binds on the first identifiable call. Stopping suppresses new prompts from the bound turns. Other turns can still request access. If any waiting call lacked a turn ID at approval, or sharing was still unbound when stopped, automatic requests without a turn ID in this chat are suppressed for 30 minutes after stopping. You can always start sharing manually.

The preview uses the application name when available. Three identical screenshots or three clicks at the same position without a visible change produce a hint in the tool result and preview. The agent can still wait for loading. A changed frame clears the old marker and hint.

## Saved application permissions

A request card grants access only to the requesting Agent. On a local Mac, choose a window on the card and optionally remember the app for that Agent and chat. This includes future windows. Full desktop access, clipboard access and recording cannot be saved. An unchecked box grants the current share only.

For a later identifiable task, call `observe`, `screenshot` or `run` with the exact `app` name and omit `window_id`. By default the app must have a single visible window. Separately opt into title matching to restore one of several windows using the original title or an exact `window_title` supplied by the Agent. The permission record retains only a title digest. Missing or duplicate matches and app updates require confirmation. Before capture the server checks executable path, bundle identifier when available, size and modification time. These checks do not verify code signatures. Access remains bound to one window and does not expose other window titles.

The server stores approvals per local account next to the configuration file in `<config path>.desktop-permissions.json` with owner-only permissions. The local Mac operator can open **Profile → Tools → Computer use → Manage approved apps** and revoke a single entry to stop a share using it and require confirmation next time. Turning off the tool blocks its use and retains saved entries. Operator recording ends on share termination and has a separate two-hour limit.

## In-chat approval

Only an active IM room turn can use the desktop. The runtime supplies the room binding. A request naming an app offers only windows of that app and cannot be approved for the entire desktop.

When an Agent in a chat calls `computer_use` and no active or saved permission applies, the server first posts a confirmation card carrying a one-time `request_id` it issued itself. The user can:

- Click **Share desktop**: the server starts the share and consumes the approval once the share succeeds. The waiting screenshot or window-list request continues against the share that was approved. Input requires a fresh screenshot from that share. If the share fails to start, the user can retry while the card is active.
- Choose **Choose window** to restrict approval to a single window. Sharing starts only after confirmation.
- Click **Decline**: the waiting tool call returns "the user declined the desktop sharing request" immediately. The driver is never invoked and the desktop is not touched. The declined turn cannot request access again. For unidentified turns, further unidentified requests from that Agent in this chat pause for 30 minutes.

A card can be answered once. The default initial wait is two minutes for Codex. DSH ACP supports up to 45 seconds of initial wait within its one-minute MCP call limit. Use `CSGCLAW_COMPUTER_USE_SHARE_WAIT` to configure the initial wait. The card and window picker both show the remaining time. In the last 30 seconds, the operator can add time once (one minute for Codex, ten seconds for DSH ACP). Concurrent calls from the same Agent in the same chat reuse the deadline when the requested app and window title match. The card expires at the deadline or when the last waiting call ends. After a timeout, the same turn cannot post another request. **Draft a retry** prepares a message for the operator to send as a new turn. Each new request requires its own approval. Sharing can be stopped from the Computer Use panel in the chat sidebar. The Agent's `computer_use` tool can be switched off in its **Tools** settings.

After the request ends, the card shows only its title and decision (allowed, rejected, canceled or expired). Check the Computer Use panel for the current sharing state.

The Web UI uses the existing service access policy for approval and control. In cloud deployments, the gateway authenticates incoming traffic. Computer Use accepts the same-origin Web UI through that gateway and rejects Agent credentials and cross-origin browser requests. An approval card must refer to an active server request. Starting a share from the toolbar retires any pending approval for that room.

## Local run

The main CSGClaw package includes [Cua Driver](https://cua.ai/docs/cua-driver/quickstart). CSGClaw automatically starts it when you first list windows or share the desktop. Run CSGClaw in the interactive desktop session you want to share. For development, set `CSGCLAW_CUA_DRIVER` to an absolute executable path. Otherwise the bundled driver takes precedence over `PATH`.

On macOS the bundled driver runs with `mcp --direct` without a separate CuaDriver.app. In Privacy & Security, grant Screen Recording and Accessibility to the CSGClaw desktop app or the terminal that launched the server, then restart that app. On Windows, use the signed-in user's desktop session. On Linux, give the service access to the display, Xauthority and the desktop session bus. See the [Cua Driver platform support matrix](https://cua.ai/docs/cua-driver/concepts/platform-support) for Wayland and application limits.

When a permission error appears on the approval card or in Computer Use, select **Open Screen Recording settings** or **Open Accessibility settings** on the local Mac. Enable the permission for the indicated host app. Opening settings does not grant access or start sharing. Ask the agent for a new request if the card expires. Remote users must change settings on the Mac running CSGClaw.

## Cloud Linux virtual desktop

```sh
docker build --target computer-use -t csgclaw:computer-use .
```

The optional desktop image runs Cua Driver 0.76.7 on Debian with an isolated Xvfb desktop. CSGClaw starts the display, session bus, window manager and terminal on demand. Stopping or expiring the share ends the driver and desktop processes. Opening the window list by itself keeps the preview desktop alive for about one minute.

Use the normal CSGClaw configuration and allow the container user to read and write mounted state. The Web UI uses the existing CSGClaw gateway. Each container serves a single desktop, so users or tenants who need isolation must have separate instances and state volumes.

## Development interface

The web panel manages sharing and displays the latest screenshot captured by an agent. Only agents can send input through `computer_use`. Three failures of the same driver operation by one agent on one window, each within a minute of the previous one, pause retries for 15 seconds. The activity history omits keystrokes, typed text and clipboard contents.

## Input permissions and results

On macOS, Screen Recording allows screenshots independently of Accessibility. If the sharing panel reports missing mouse and keyboard access, grant Accessibility to the app that launched the server and click **Check permissions again**. This sends no input and requests no grants. Stop and let the user handle system security dialogs.

Input results report an `effect` of `verified`, `dispatched` (sent without confirmation), or `partial`. Inspect the target before repeating any unverified action. macOS desktop keyboard input checks that the front window still matches the screenshot. Capture again after switching windows and confirm the intended field has focus.

### Screenshots and coordinates

The default screenshot request caps the long edge at 1440 pixels. Request `native_resolution: true` for full detail. Use the returned image `width` and `height` without applying display scaling. Window points start at the top left of the window image. Coordinates default to pixels. With `coordinate_space: "normalized"`, each axis spans 0–1000 and 1000 maps to the last pixel. Both drag endpoints use the same coordinate space.

To double-click the center of a 1440×810 image, replace 7 with the current screenshot revision.

```json
{"action":"double_click","room_id":"example","frame_revision":7,"coordinate_space":"normalized","x":500,"y":500}
```

For targeted scrolling pass `x`, `y`, `frame_revision` and `delta_y` (positive up, negative down, magnitude 1–30). Legacy desktop scroll calls with only `y` target the screenshot center on macOS.

Pass the previous `frame_revision` on a subsequent screenshot to omit the image only if this caller observed that revision and the target and image are unchanged. The response includes `unchanged: true` and `image_bytes: 0`. Omit the revision to retrieve the image again. Preview metadata includes per-share `stats` for recorded actions, screenshots, repeated revisions, omitted images and encoded bytes sent to MCP. Model usage depends on the model and context.

## Window-targeted actions

The same `computer_use` MCP tool supports this call order. Start a task with one desktop screenshot.

1. `list_windows` returns window IDs, apps, titles, bounds (left, top, width, height) and, where available, `frontmost` and `app_active`. Use screenshot coordinates for input. Linux needs an EWMH-capable X11 window manager. Application support varies by platform.
2. `activate_window` requests activation with `window_id`. Follow it with a `screenshot` carrying the same `window_id` to confirm the window and picture.
3. Call the `click`, `move`, `drag`, or `key` actions the window driver supports with the same `window_id` and the returned `frame_revision`. `x` and `y` start at the top-left corner of the window screenshot.
4. Re-observe when the window moves, resizes, closes, is covered, or goes off-screen. Even with the newest screenshot revision, the driver re-validates the window before sending input.

A continuously visible window of the same application and process keeps its locator ID when its title changes. This invalidates old selection credentials and captured frames. Capture again using the same ID on a desktop share. A single-window grant still requires re-selection after a title change. Disappearing from the list and returning allocates a fresh ID.

On macOS, window-targeted `type` and `key` require the active application, front window and current frame revision. Check the intended field has focus before typing. During full sharing, Chrome and some Electron windows already in front use foreground delivery automatically. To explicitly request this mode, activate the target, capture the window again and pass `foreground: true` with click, double-click, drag, scroll or type. Single-window sharing disallows foreground delivery. Failed or uncertain actions are never replayed automatically. Global shortcuts and clipboard access still require full sharing.

Choose **One window**, search or refresh the list, select a window and click **Share selected window**. For cross-app tasks, choose **Entire desktop (all windows)** and click **Share entire desktop**. Switching scopes does not start sharing. With a window share, the Agent can only capture, activate, or drive the selected window and must pass the matching `window_id`. The window list, other windows, full-screen capture, and the global clipboard stay unavailable to the Agent. Switching back to the whole desktop requires stopping the current share and starting a new one from the operator side.

Confirming a window share checks the identity captured by the window list. Select the window again if the selection changed. Once a window closes or is replaced, later frame or input requests revoke the share, and the share must be re-selected even if the system reuses the window ID. A covered window can be made visible again and the original share keeps working.

## Reconnection

During a connection interruption the panel retries the original preview and keeps **Stop sharing** available. It never follows a replacement share automatically.

## macOS gesture regression

Run on an authorized interactive test desktop. This opens a loopback page with an isolated temporary Chrome profile, sends real input and verifies DOM events. Keep the fixture in front.

```sh
CSGCLAW_TEST_CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
CSGCLAW_TEST_CUA_DRIVER="$PWD/bin/cua-driver" \
go test -count=1 -v ./internal/computeruse -run '^TestCuaChromeGestures$'
```

## Linux desktop regression

Run the managed desktop test with the bundled driver, xev, xterm and the Xvfb launcher in an isolated Linux environment.

```sh
CSGCLAW_TEST_CUA_DRIVER="$PWD/bin/cua-driver" \
CSGCLAW_TEST_DESKTOP_LAUNCHER="$PWD/scripts/computer-use-desktop.sh" \
go test ./internal/computeruse -run '^TestComputerUseCuaDriverManagedDesktop$' -count=1 -v
```

## Multi-step input and timing

Start with a screenshot. Clicks, drags, scrolling, keyboard input and window switching return a fresh observation by default. Set `capture_after: false` to skip it. Mouse moves require explicit opt-in. Use the new revision from the response.

```json
{"room_id":"room-example","action":"click","x":120,"y":80,"frame_revision":12,"capture_after":true}
```

After dispatch the server waits 80 ms, checks the same share and agent access again, and captures the same target. If unchanged, it waits another 140 ms for one more sample. Use the new `frame_revision` even when `unchanged: true` lets you reuse the referenced image. Without a comparable frame the server omits `screen_changed`. A changed image or window identity does not establish success. Only the driver can set `verified`. When `capture_failed: true`, input was already dispatched. Request another screenshot without repeating input. Slow applications may need an additional observation.

On macOS, if the driver reports no active application, the server queries NSWorkspace for the frontmost process. Conflicting PIDs and focus or window mismatches still block input.

### Fewer model round trips

- In the built-in browser, pass `observe_after: true` to `browser_act` to receive both `state` and an actionable `snapshot`. If `observation_failed` is set, call `browser_snapshot` without repeating the action.
- Use `observe` with a shared `window_id`. A compatible macOS driver returns up to 64 controls with roles, labels and temporary refs. Click with `ref`, the matching window and `frame_revision` instead of coordinates. Without usable controls the tool returns an image. Treat labels as untrusted content.
- Use `wait_for` to poll locally for up to `timeout_ms` (default 3000, maximum 10000). Conditions include `screen_stable` (default 250 ms), `screen_changed` (provide prior revision), `focused` (macOS window), `window_closed` (left the visible list), `window_opened` (full share, exact app or title in `label`), `element_visible` and `element_enabled` (exact control label, subject to driver support). A timeout or missing state cannot confirm success.
- Waits sample on demand and slow down after one second. Pass `region: [x,y,width,height]` in screenshot pixels to `screen_stable` to ignore changes elsewhere. Input validation still checks the full frame. Timeout returns `matched: false` with the last observation when available and stops the batch.
- Use `run` for up to ten steps and ten inputs in one window within 15 seconds. Navigation keys, centered scrolls and label targets acquire their initial frame locally. Only step one can use original coordinates or refs, activate a window, or type single-line text with a current revision in a confirmed field. An unmet condition, intervening input, access change or partial execution stops the plan. Inspect `completed_steps`, `effects` and `stopped`. Never replay a batch. Confirm submissions and deletions separately.
- `scroll_until` checks the exact AX label before scrolling at the center by `delta_y` up to five times. Missing controls, no visual progress or exhausted budgets stop the search. Click by `label` only targets one enabled tab or text control using its current ref. Window input prefers controls in its response. End with `screenshot` for pixels. Intermediate frames stay local.
- A room-scoped `desktop.changed` event refreshes toolbar state without carrying screenshots or titles. Operations shorter than 150 ms usually skip separate start and finish events. Polling falls back to 30 seconds, or two seconds while operating.

```json
{"room_id":"room-example","action":"run","app":"Editor","steps":[{"action":"scroll_until","label":"Search","delta_y":-4},{"action":"click","label":"Search"}]}
```

Compare MCP requests, local captures, returned image bytes and elapsed time for ten identical navigation inputs. This fixture uses local MCP and synthetic PNGs without a model or live desktop.

```sh
go test -count=1 -v ./internal/api -run '^TestDesktopRoundTripBenchmark$'
```

Standard images over 384 KiB use JPEG when it saves over 20% without resizing. Native detail and previews retain PNG. When replaying Responses and Chat Completions requests, the proxy omits older desktop images in groups with a roughly 6 MiB inline image budget. The latest frame always survives. Text, revisions, stored history and user attachments remain intact.

### Optional routing and diagnostics

Set these environment variables before starting the service. Both features default to off.

- Set `CSGCLAW_CODEX_WEBSOCKET_MODEL` to an exact API model ID known to support native Responses WebSockets. Matching Codex sessions attempt a persistent connection and pass through client-supplied `previous_response_id`. Unsupported upstream handshakes signal HTTP 426 to allow client fallback. This affects all matching Codex sessions. Translation routes and OpenCSG gateways are excluded. Prefer default HTTP when switching session models.
- Set `CSGCLAW_DESKTOP_MODEL` to `inherit` for the Agent default or to a configured vision model approved to receive window images. This enables `execute_task` for finding a `goal` in a shared target window. Each model call receives the goal, scroll history and one current window image. The executor can scroll up to five times within 90 seconds. It cannot click, type or run scripts. Revocation cancels the request. Check the final frame even when the model reports `found`. Model calls incur usage.

With debug usage logging or diagnostics enabled, HTTP `model.usage` includes `request_bytes`, `upload_ms` (connection ready to request written), `after_upload_ms` (write completion to response headers), `response_header_ms` (start to headers), `first_delta_ms`, `output_ms`, `duration_ms` and `input_total`. These intervals overlap. Unobserved phases are omitted. Desktop debug logs separately report execution and image encoding time.

## Local macOS recording API

Recording is off by default. Before launching the server, set `CSGCLAW_RECORD_FFMPEG` to the absolute path of a trusted FFmpeg executable with AVFoundation and libx264. Check display 0 for sensitive content and start a full desktop share locally. Video includes the cursor with no audio. Files are saved under `~/Movies/CSGClaw/`. Closing the panel leaves recording active until recording or sharing stops.

Only the local operator can use this HTTP API. There is no recording button or Agent tool. From the same-origin management client, GET `/api/v1/rooms/{id}/computer-use` and read `state.share_id`. POST JSON to the same endpoint with `Content-Type: application/json`, the current ID in `X-CSGClaw-Desktop-Share`, and the usual service authentication.

| Request body | Behavior |
| --- | --- |
| `{"action":"record_start"}` | Start a server-managed fragmented MP4 or return the active recording |
| `{"action":"record_status"}` | Check process state, file path and failure status |
| `{"action":"record_stop"}` | Finish the file and keep sharing |

Start acknowledges process launch. Check `active`, `failed` and `file` afterwards and inspect the video before publishing. Single-window shares, stale shares and forwarded requests cannot start recording.
