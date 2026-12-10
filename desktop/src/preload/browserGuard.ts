import { ipcRenderer } from "electron";

// Sandboxed preload scripts cannot require local CommonJS modules at runtime.
// Keep these channels and the blocked event list inlined; the shared contract
// lives in ../shared/browserControl.ts and browserGuard.test.ts asserts parity.
const LOCK_CHANNEL = "csgclaw:browser-input-lock";
const LOCK_ACK_CHANNEL = "csgclaw:browser-input-lock:ack";
const BLOCKED_EVENTS = [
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

// The gate runs in the page's DOM, but the desktop tsconfig intentionally has
// no DOM lib. Declare only the slice this file uses.
type DomEvent = {
  preventDefault(): void;
  stopImmediatePropagation(): void;
};
type DomWindow = {
  addEventListener(
    type: string,
    listener: (event: DomEvent) => void,
    options: { capture: boolean; passive: boolean },
  ): void;
};
declare const window: DomWindow;

// The gate is inactive for ordinary browsing: when the main process has not
// taken control of the view, every listener below returns immediately.
let locked = false;

function blockUserInput(event: DomEvent): void {
  if (!locked) return;
  // Capture-phase listeners run before page handlers, so stopping propagation
  // here keeps a locked page from observing the event at all.
  event.preventDefault();
  event.stopImmediatePropagation();
}

for (const type of BLOCKED_EVENTS) {
  window.addEventListener(type, blockUserInput, {
    capture: true,
    passive: false,
  });
}

ipcRenderer.on(LOCK_CHANNEL, (_event, value: unknown) => {
  locked = value === true;
  // Acknowledge so the main process knows the gate is applied before it
  // dispatches Agent input through CDP.
  ipcRenderer.send(LOCK_ACK_CHANNEL, locked);
});
