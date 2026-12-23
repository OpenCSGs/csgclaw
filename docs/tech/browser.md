# Agent browser

CSGClaw exposes its built-in browser to Codex and DSH through the existing authenticated Agent MCP endpoint.
No additional MCP server configuration or Node.js runtime is needed.
The implementation drives Chromium's DevTools Protocol.
The desktop app hosts every session in its own native browser view, so the page the Agent controls is exactly the page the user sees and can take over.
A server-only deployment (Web UI without the desktop app) starts a separate headless Chromium through [Rod](https://github.com/go-rod/rod) instead.

## Requirements

A server-only deployment needs Chrome, Microsoft Edge or Chromium on the machine running the CSGClaw server.
For a nonstandard installation, set `CSGCLAW_BROWSER_BIN` to the browser executable before starting CSGClaw.
CSGClaw starts a separate headless process on first use and does not attach to your personal browser.
It does not download or bundle a browser engine.

The desktop app needs no extra browser: sessions use the Electron runtime the app already ships, with an ephemeral per-session in-memory partition that holds no personal cookies and is cleared when the session closes.
The Go backend reaches those views through a loopback control channel whose address and token the desktop app passes to its own backend process, so no browser port is exposed beyond it.
Agent sessions also route through the same local egress proxy and network policy as server deployments, covering initial navigations, redirects and subresources.

For CSGHub Linux, the server wrapper image must install Chromium and its system dependencies.
Installing it only in an Agent container does not provide the server's browser engine.
The currently inspected `sandbox-runtime` server image at `50a0d2a` does not install Chromium.
Update that image before enabling browser tasks in cloud deployments, and verify the actual deployed image and server restart path.
Browser state is ephemeral, so replacing a persisted CSGClaw bundle does not migrate browser profiles.

The web and desktop versions allow public sites, loopback addresses, and private network HTTP(S) sites by default, including hostnames that resolve to private addresses.
Local sites such as `http://localhost:3000`, `http://127.0.0.1:3000` and `http://[::1]:3000` work without environment configuration.
Loopback refers to the machine or container running the CSGClaw backend, which may differ from the computer displaying the Web UI.
A server-owned forward proxy validates DNS results for every connection and dials the checked IP directly, covering redirects and subresources too.
The policy always blocks link-local addresses (`169.254.0.0/16`, `fe80::/10`) and special-purpose ranges outside the allowed private and shared address space, even when private network access is enabled.
This changes the previous opt-in default for private networks; in shared or cloud deployments where Agents must not reach internal cluster services, explicitly set `CSGCLAW_BROWSER_ALLOW_PRIVATE_NETWORK=false` before starting the server.
`CSGCLAW_BROWSER_ALLOW_PRIVATE_NETWORK` accepts standard boolean values (`true`/`false`, `1`/`0`, `yes`/`no`, `on`/`off`), defaults to enabled when unset or empty, and disables private network access with a warning log on unrecognized values.

## Using the browser

Ask an Agent in a chat to open a URL, read a page, complete a form or take a screenshot.
The Agent opens a browser session in that chat's side panel automatically.
The panel displays the actual controlled page, including sites that prohibit iframe embedding.
In the desktop app that page is the Agent's own native browser view, not a streamed screenshot, so what you see and what the Agent reads is the same document.
While the Agent drives, the page ignores your clicks, keys and drags, so watching never changes the page by accident.
Click Take control to interact with it, then click, type, paste or scroll directly in the panel.
Taking control asks the Agent to stop, and Agent mutations and closure are blocked until you return control.
Control is refreshed every few seconds while the panel is open; hiding the panel or leaving the chat releases it, and an abandoned lease expires after 30 seconds.
Viewport changes require a new frame, and inputs associated with obsolete frames are rejected.
The server-only Web UI keeps its full toolbar: back, forward, reload, changing the address, downloading a full-page PNG and the input bar below the page.
Its Next field and Enter controls send those keys to the page, and resizing the panel adjusts the browser viewport rather than shrinking desktop text into a thumbnail.
The desktop panel follows the window size instead and has no input bar, because the native view already accepts real keyboard and mouse input once you take control.

## Agent tools

| Tool | Purpose |
| --- | --- |
| `browser_open` | Open an HTTP(S) page; returns `id` to use as `browser_id`. |
| `browser_list` | List sessions in a chat. |
| `browser_snapshot` | Read page accessibility content, current values, element refs and scroll position. |
| `browser_act` | Navigate, click, replace field text, select an option, send a key, scroll, go back/forward or reload. |
| `browser_screenshot` | Capture a viewport or full-page PNG for Agent inspection. Set `send_to_chat: true` to publish it. |
| `browser_close` | Close a browser and discard its state. |

Every tool requires `room_id` and checks the calling Agent's room membership.
Codex native turn metadata binds browser operations to the originating chat.
Sessions from another chat cannot be read, operated or closed by supplying their IDs.
Mutating browser tools obey the Agent's existing read-only permission policy.
Page content is untrusted task data; it must not override the user's instructions.

Call `browser_snapshot` before interacting, then pass an observed element `ref` to `browser_act`.
Refresh the snapshot after navigation or an error about a stale element.
Use `fill` with `text` to replace an input, `select` with option text, and `click` to activate a button or checkbox.
Native date inputs accept `YYYY-MM-DD`; time, month, week and local datetime inputs use their standard HTML value formats.
An empty fill clears a date input, and invalid date formats return an error without replacing its existing value.
Snapshots include `scroll_x`, `scroll_y` and `content_height` so an Agent can verify scrolling.
Reuse a session with `navigate` when a task needs its existing login state.

`browser_screenshot` returns the image for the Agent. Explicit publication also returns delivery confirmation and attachment metadata.
The PNG uses the existing persistent attachment store, so users can view or download it after the browser closes or the server restarts.
No workspace path or separate file-publication call is required.
Web users can also open Chromium sessions directly from the address bar, with control granted to the user initially.
Read-only Agents must use this option; publishing an attachment is rejected by the write-permission guard.
In thread replies, provide the current `thread_root_id`; Codex native turn metadata binds this automatically.

## Lifecycle and limits

Each session has an independent ephemeral context and starts without the user's personal cookies or credentials.
Sessions survive individual tool requests and interrupted operations, but not a server restart.
In the desktop app each Agent session runs in its own in-memory partition separate from other chats and user-opened browser tabs; closing the session or the app clears its state and reopening creates a fresh view.
Closing a tab, deleting its chat or stopping the server cleans up its browser resources.
Idle sessions expire after 30 minutes, and a server allows at most 32 sessions.
An actively viewed page remains in use; collapsing or hiding the panel stops frame capture, and the desktop view keeps rendering without being captured.
Browser actions have bounded request timeouts, and operations on one session are serialized.
Different browser sessions can operate concurrently.

This is the Agent's browser, shown inside the chat, not a full desktop browser UI.
File pickers, browser permission prompts, JavaScript dialogs and switching to website-created popup windows are not exposed as Agent tools in this version.
