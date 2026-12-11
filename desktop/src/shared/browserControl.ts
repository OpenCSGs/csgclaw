// Desktop browser control contract. The Electron main process exposes a
// loopback HTTP RPC to the Go sidecar and gates human input with a sandboxed
// browser preload. Sandboxed preload scripts cannot require local modules, so
// src/preload/browserGuard.ts inlines these values and its test asserts the
// two definitions stay in sync.
export const BrowserControlEnvironment = {
  rpc: "CSGCLAW_DESKTOP_BROWSER_RPC",
  token: "CSGCLAW_DESKTOP_BROWSER_TOKEN",
} as const;

export const BrowserInputChannel = {
  // Main process -> browser preload: the Agent owns the view's input.
  lock: "csgclaw:browser-input-lock",
  // Browser preload -> main process: the capture-phase gate is applied.
  lockAck: "csgclaw:browser-input-lock:ack",
} as const;

// Composite operations the Go side sends instead of raw `Input.*` pairs. A
// click is three CDP mouse events and a key stroke is a keyDown/keyUp pair;
// sent as separate RPCs the gate would re-lock the page between the halves.
export const BrowserControlMethod = {
  click: "CsgClaw.click",
  key: "CsgClaw.key",
} as const;

// Capture-phase blocking covers what the CDP fallback must stop. `wheel` stays
// available so a bystander can only scroll a locked page, never act on it.
// Pointer events are included because pages frequently attach their click
// side effects to `pointerdown` instead of `mousedown`.
export const BrowserInputBlockedEvents = [
  "mousedown",
  "mouseup",
  "click",
  "dblclick",
  "auxclick",
  "contextmenu",
  "dragstart",
  "pointerdown",
  "pointerup",
  "keydown",
  "keypress",
  "beforeinput",
  "compositionstart",
  "compositionupdate",
  "compositionend",
] as const;
