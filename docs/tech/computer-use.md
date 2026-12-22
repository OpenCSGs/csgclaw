# Computer Use

The desktop is never shared by default, and no key has to be generated or injected. Either open the chat toolbar, choose **Computer Use**, select a scope and confirm sharing, or let an Agent ask for access during a task and confirm the request card in the chat. Once the whole desktop is shared, Agents with write access in that chat can use the platform MCP `computer_use` tool to take screenshots, drive the mouse and keyboard, use the system window-switcher shortcut, and read or write the text clipboard.

When the capability is available, the platform registers `computer_use` automatically for every non read-only Agent; there is nothing to configure per Agent. To take the capability away from one Agent, switch off **Computer Use** in that Agent's **Tools** settings. The opt-out is stored per Agent: the tool is neither registered nor allowed afterwards, and turning it back on restores automatic registration.

The chat toolbar shows time remaining and lets you stop sharing. Open the sharing indicator to see the latest agent screenshot, any action in progress and the last three action results. Screenshots may contain sensitive text. Share just the target window when possible.

Closing the panel leaves sharing active. Sharing lasts up to 30 minutes. **Stop sharing** revokes access until you approve another share. Coordinate actions must reference the newest screenshot revision observed by the caller. Agents that capture the same unchanged image can use the same revision. The revision expires when the picture changes or an input is sent.

The first version exposes one desktop per CSGClaw instance and shares it with one chat at a time. Use it on a personal instance or in an isolated container, and share it only with Agents you trust. Cloud deployments reach the Web UI over HTTPS; operator requests are checked against the signed-in user and room membership. Stopping a share revokes access, while desktop applications and the clipboard keep running in the signed-in session.

When several calls share a card, approval binds sharing to all identifiable turns still waiting. Sharing ends when the last bound turn completes, stops or its lease expires. With no pending request, a toolbar share binds on the first identifiable call. Stopping suppresses new prompts from the bound turns. Other turns can still request access. If any waiting call lacked a turn ID at approval, or sharing was still unbound when stopped, automatic requests without a turn ID in this chat are suppressed for 30 minutes after stopping. You can always start sharing manually.

The preview uses the application name when available. Three identical screenshots or three clicks at the same position without a visible change produce a hint in the tool result and preview. The agent can still wait for loading. A changed frame clears the old marker and hint.

## In-chat approval

When an Agent in a chat calls `computer_use` and that chat has no shared desktop, the server first posts a confirmation card carrying a one-time `request_id` it issued itself. The user can:

- Click **Share desktop**: the server starts the share and consumes the approval once the share succeeds. The waiting screenshot or window-list request continues against the share that was approved. Input requires a fresh screenshot from that share. If the share fails to start, the user can retry while the card is active.
- Choose **Choose window** to restrict approval to a single window. Sharing starts only after confirmation.
- Click **Decline**: the waiting tool call returns "the user declined the desktop sharing request" immediately. The driver is never invoked and the desktop is not touched.

A card can be answered once. After a share starts or the request is declined, another click returns `desktop_approval_invalid`. The wait is 30 seconds by default and can be changed with `CSGCLAW_COMPUTER_USE_SHARE_WAIT`. Concurrent calls in the same chat reuse one live card. The card expires when the last waiting call times out or ends. The card is posted as the requesting Agent, so the user can see who is asking. Sharing expires within 30 minutes and can be stopped from the Computer Use panel in the chat sidebar. The Agent's `computer_use` tool can be switched off in its **Tools** settings.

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

The default screenshot request caps the long edge at 1440 pixels. Request `native_resolution: true` for full detail. Use the returned PNG `width` and `height` without applying display scaling. Window points start at the top left of the window image. Coordinates default to pixels. With `coordinate_space: "normalized"`, each axis spans 0–1000 and 1000 maps to the last pixel. Both drag endpoints use the same coordinate space.

To double-click the center of a 1440×810 image, replace 7 with the current screenshot revision.

```json
{"action":"double_click","room_id":"example","frame_revision":7,"coordinate_space":"normalized","x":500,"y":500}
```

For targeted scrolling pass `x`, `y`, `frame_revision` and `delta_y` (positive up, negative down, magnitude 1–30). Legacy desktop scroll calls with only `y` target the screenshot center on macOS.

Pass the previous `frame_revision` on a subsequent screenshot to omit the PNG only if this caller observed that revision and the target and image are unchanged. The response includes `unchanged: true` and `image_bytes: 0`. Omit the revision to retrieve the PNG again. Preview metadata includes per-share `stats` for recorded actions, screenshots, repeated revisions, omitted images and PNG bytes sent to MCP. Model usage depends on the model and context.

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

Start with a screenshot. Set `capture_after: true` on a mouse, keyboard or window action to request a fresh observation in the same call. Use the coordinates and revision from the current screenshot.

```json
{"room_id":"room-example","action":"click","x":120,"y":80,"frame_revision":12,"capture_after":true}
```

After dispatch the server waits 200 ms, checks the same share and agent access again, and captures the same target. Use the new `frame_revision` even when `unchanged: true` lets you reuse the referenced image. Without a comparable frame the server omits `screen_changed`. A changed image or window identity does not establish success. Only the driver can set `verified`. When `capture_failed: true`, input was already dispatched. Request another screenshot without repeating input. Slow applications may need an additional observation.

On macOS, if the driver reports no active application, the server queries NSWorkspace for the frontmost process. Conflicting PIDs and focus or window mismatches still block input.

When replaying Responses requests, the server omits the oldest eight identified CSGClaw desktop images at a time once there are at least twelve. The most recent four to eleven images, text and revisions remain. Stored conversations and user attachments are unaffected. With usage debug logging or diagnostics enabled, compare `first_delta_ms`, `duration_ms` and `input_total` on HTTP `model.usage` records. The first delta measures observed streamed output such as text, reasoning or tool calls. Heartbeats are ignored and the field is omitted when no delta is recognized.

## Local macOS recording API

Recording is off by default. Before launching the server, set `CSGCLAW_RECORD_FFMPEG` to the absolute path of a trusted FFmpeg executable with AVFoundation and libx264. Check display 0 for sensitive content and start a full desktop share locally. Video includes the cursor with no audio. Files are saved under `~/Movies/CSGClaw/`. Closing the panel leaves recording active until recording or sharing stops.

Only the local operator can use this HTTP API. There is no recording button or Agent tool. From the same-origin management client, GET `/api/v1/rooms/{id}/computer-use` and read `state.share_id`. POST JSON to the same endpoint with `Content-Type: application/json`, the current ID in `X-CSGClaw-Desktop-Share`, and the usual service authentication.

| Request body | Behavior |
| --- | --- |
| `{"action":"record_start"}` | Start a server-managed fragmented MP4 or return the active recording |
| `{"action":"record_status"}` | Check process state, file path and failure status |
| `{"action":"record_stop"}` | Finish the file and keep sharing |

Start acknowledges process launch. Check `active`, `failed` and `file` afterwards and inspect the video before publishing. Single-window shares, stale shares and forwarded requests cannot start recording.
