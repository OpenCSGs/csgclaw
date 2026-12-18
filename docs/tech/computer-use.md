# Computer Use

The desktop is never shared by default, and no key has to be generated or injected. Either open the chat toolbar, choose **Computer Use**, and click **Share desktop**, or let an Agent ask for access during a task and confirm the request card in the chat. Once the whole desktop is shared, Agents with write access in that chat can use the platform MCP `computer_use` tool to take screenshots, drive the mouse and keyboard, use the system window-switcher shortcut, and read or write the text clipboard.

When the capability is available, the platform registers `computer_use` automatically for every non read-only Agent; there is nothing to configure per Agent. To take the capability away from one Agent, switch off **Computer Use** in that Agent's **Tools** settings. The opt-out is stored per Agent: the tool is neither registered nor allowed afterwards, and turning it back on restores automatic registration.

**Watch desktop** joins a share that is already active. **Take control** pauses Agent access to the desktop. Clicking the picture drives the mouse, and once the picture has focus keyboard keys and the text field can send Unicode input to the remote application. **Release control** lets the Agent take a fresh screenshot and continue. Closing the window asks the client to release control, and a takeover that nobody renews ends after about 30 seconds when the connection drops. The Web UI renews control independently of frame polling while the operator holds a drag. Sharing expires after 30 minutes, and **Stop sharing** ends it sooner. Takeover and release wait for the action in flight and reject a stale request that is still waiting. The new controller has to capture a fresh screenshot. Coordinate actions must reference the newest screenshot revision observed by the caller. Agents that capture the same unchanged image can use the same revision. The revision expires when the picture changes or an input is sent.

The first version exposes one desktop per CSGClaw instance and shares it with one chat at a time. Use it on a personal instance or in an isolated container, and share it only with Agents you trust. Cloud deployments reach the Web UI over HTTPS; operator requests are checked against the signed-in user and room membership. Stopping a share revokes access, while desktop applications and the clipboard keep running in the signed-in session.

## In-chat approval

When an Agent in a chat calls `computer_use` and that chat has no shared desktop, the server first posts a confirmation card carrying a one-time `request_id` it issued itself. The user can:

- Click **Share desktop**: the server starts the share and consumes the approval once the share succeeds. The waiting screenshot or window-list request continues against the share that was approved. Input requires a fresh screenshot from that share. If the share fails to start, the user can retry while the card is active.
- Click **Decline**: the waiting tool call returns "the user declined the desktop sharing request" immediately. The driver is never invoked and the desktop is not touched.

A card can be answered once. After a share starts or the request is declined, another click returns `desktop_approval_invalid`. The wait is 30 seconds by default and can be changed with `CSGCLAW_COMPUTER_USE_SHARE_WAIT`. Concurrent calls in the same chat reuse one live card. The card expires when the last waiting call times out or ends. The card is posted as the requesting Agent, so the user can see who is asking. Sharing still expires after 30 minutes and can be stopped from the Computer Use panel in the chat sidebar. The Agent's `computer_use` tool can be switched off in its **Tools** settings.

The Web UI uses the existing service access policy for approval and control. In cloud deployments, the gateway authenticates incoming traffic. Computer Use accepts the same-origin Web UI through that gateway and rejects Agent credentials and cross-origin browser requests. An approval card must refer to an active server request. Starting a share from the toolbar retires any pending approval for that room.

## Local run

Install [Cua Driver](https://cua.ai/docs/cua-driver/quickstart) and run it in the same interactive desktop session as CSGClaw. CSGClaw looks for `cua-driver` alongside its executable and on `PATH`. Set `CSGCLAW_CUA_DRIVER` to an absolute executable path when necessary.

On macOS, grant Screen Recording and Accessibility permissions to Cua Driver. On Windows, use the signed-in user's desktop session. On Linux, give the service access to the display, Xauthority and the desktop session bus. See the [Cua Driver platform support matrix](https://cua.ai/docs/cua-driver/concepts/platform-support) for Wayland and application limits.

## Cloud Linux virtual desktop

```sh
docker build --target computer-use -t csgclaw:computer-use .
```

The optional desktop image runs Cua Driver 0.76.7 on Debian with an isolated Xvfb desktop. CSGClaw starts the display, session bus, window manager and terminal on demand. Stopping or expiring the share ends the driver and desktop processes. Opening the window list by itself keeps the preview desktop alive for about one minute.

Use the normal CSGClaw configuration and allow the container user to read and write mounted state. The Web UI uses the existing CSGClaw gateway. Each container serves a single desktop, so users or tenants who need isolation must have separate instances and state volumes.

## Development interface

`internal/computeruse.Driver` receives the unified desktop actions. `Session` serializes actions and owns the share scope and takeover state, and the API and MCP calls use the same instance. Screenshots return PNG plus `X-CSGClaw-Desktop-Frame` over the API, and an image plus `frame_revision` over MCP. Clicks, moves, and drags after a takeover send that revision back as `frame_revision`. The display and permissions needed for a screenshot are checked before each share, and the reason is shown in the Web UI when it fails. Screenshots and keystrokes run inside the target desktop session.

## Window-targeted actions

The same `computer_use` MCP tool supports this call order. Start a task with one desktop screenshot.

1. `list_windows` returns window IDs and titles. Linux needs an EWMH-capable X11 window manager. The macOS and Windows adapters still need verification on those systems.
2. `activate_window` requests activation with `window_id`. Follow it with a `screenshot` carrying the same `window_id` to confirm the window and picture.
3. Call the `click`, `move`, `drag`, or `key` actions the window driver supports with the same `window_id` and the returned `frame_revision`. `x` and `y` start at the top-left corner of the window screenshot.
4. Re-observe when the window moves, resizes, closes, is covered, or goes off-screen. Even with the newest screenshot revision, the driver re-validates the window before sending input.

CSGClaw checks the selected Cua Driver process, window ID and title. A changed title or window identity may require selecting the window again. Window input uses an exact window target and background delivery. Capture and input support depend on the operating system and application. Global shortcuts and clipboard actions still require a whole-desktop share.

In the Web UI you can share the entire desktop, or choose **Choose a window** and share one entry from the list. With a window share the user sees the cropped window and can take over and click it; the Agent can only capture, activate, or drive the selected window and must pass the matching `window_id`. The window list, other windows, full-screen capture, and the global clipboard stay unavailable to the Agent. Switching back to the whole desktop requires stopping the current share and starting a new one from the operator side.

Confirming a window share checks the identity captured by the window list. Select the window again if the selection changed. Once a window closes or is replaced, later frame or input requests revoke the share, and the share must be re-selected even if the system reuses the window ID. A covered window can be made visible again and the original share keeps working.

## Disconnects and handoff

The Web UI shows the current control state. During a short network interruption the panel keeps the share and retries frames. Input queued before the reconnect is dropped, and an action whose result is unknown is not replayed. After a successful reconnect the user continues from the newly received picture.

Control expires after about 30 seconds without renewal. The expired operator falls back to watching and has to take control again. If the original share stopped or was replaced, the panel asks you to watch or share again. After **Release control**, the Agent must take a new screenshot before acting again.

## Linux desktop regression

Run the managed desktop test with Cua Driver and the Xvfb launcher installed in an isolated Linux environment.

```sh
CSGCLAW_TEST_CUA_DRIVER=/absolute/path/to/cua-driver \
CSGCLAW_TEST_DESKTOP_LAUNCHER="$PWD/scripts/computer-use-desktop.sh" \
go test ./internal/computeruse -run '^TestComputerUseCuaDriverManagedDesktop$' -count=1 -v
```
