import { request, resolveRequestPath } from "./client";

export type BrowserSession = {
  id: string;
  room_id: string;
  url: string;
  title: string;
  revision: number;
  user_controlled?: boolean;
  width: number;
  height: number;
  can_go_back: boolean;
  can_go_forward: boolean;
  /** 会话运行位置：desktop 表示页面由 Electron 原生视图承载，server 为服务端流式截图。 */
  host?: "desktop" | "server";
};

export type BrowserCommand = {
  action:
    | "navigate"
    | "back"
    | "forward"
    | "reload"
    | "pointer"
    | "pointer_down"
    | "pointer_move"
    | "pointer_up"
    | "type"
    | "key"
    | "scroll"
    | "resize"
    | "renew";
  url?: string;
  text?: string;
  key?: string;
  x?: number;
  y?: number;
  width?: number;
  height?: number;
};

function browserPath(roomID: string, id?: string) {
  return `/api/v1/rooms/${encodeURIComponent(roomID)}/browsers${id ? `/${encodeURIComponent(id)}` : ""}`;
}

export function fetchBrowserSessions(roomID: string, signal?: AbortSignal) {
  return request<BrowserSession[]>(browserPath(roomID), { signal });
}

export function closeBrowserSession(roomID: string, id: string) {
  return request<void>(browserPath(roomID, id), { method: "DELETE" });
}

const controlHeader = "X-CSGClaw-Browser-Control";
const frameHeader = "X-CSGClaw-Browser-Frame";
export type BrowserControl = { session: BrowserSession; token: string };
export class BrowserControlExpired extends Error {}

export function takeBrowserControl(roomID: string, id: string) {
  return request<BrowserControl>(browserPath(roomID, id), { method: "POST", json: { action: "takeover" } });
}
export function releaseBrowserControl(roomID: string, id: string, token: string, keepalive = false) {
  return request<BrowserSession>(browserPath(roomID, id), {
    method: "POST",
    json: { action: "release" },
    keepalive,
    headers: { [controlHeader]: token },
  });
}
// Native desktop viewers drive the page without asking Go for frames, so the
// control lease has to be renewed explicitly while the user holds it.
export function renewBrowserControl(roomID: string, id: string, token: string) {
  return browserCommand(roomID, id, { action: "renew" }, token);
}
export function browserCommand(roomID: string, id: string, command: BrowserCommand, token = "", revision = "") {
  return request<BrowserSession>(browserPath(roomID, id), {
    method: "POST",
    json: command,
    headers: { [controlHeader]: token, [frameHeader]: revision },
  });
}

export function browserScreenshotURL(roomID: string, id: string) {
  return resolveRequestPath(browserPath(roomID, id));
}

export async function fetchBrowserFrame(roomID: string, id: string, signal: AbortSignal, token = "") {
  const response = await fetch(browserScreenshotURL(roomID, id), {
    signal,
    cache: "no-store",
    headers: token ? { [controlHeader]: token } : undefined,
  });
  if (response.status === 409) throw new BrowserControlExpired("Browser control expired");
  if (!response.ok) throw new Error(`Browser frame: ${response.status}`);
  return { blob: await response.blob(), revision: response.headers.get(frameHeader) || "" };
}

// Binary messages contain a big-endian viewport revision and optional JPEG.
// A heartbeat has just the revision, even when Chromium has stopped painting.
export function watchBrowserFrames(
  roomID: string,
  id: string,
  onFrame: (revision: string, blob?: Blob) => void,
  onOffline: () => void,
) {
  const url = new URL(browserScreenshotURL(roomID, id), document.baseURI);
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  url.searchParams.set("stream", "1");
  let socket: WebSocket | undefined;
  let timer: ReturnType<typeof setTimeout>;
  let stopped = false;
  let delay = 1000;
  function disconnect() {
    clearTimeout(timer);
    const previous = socket;
    socket = undefined;
    previous?.close();
    if (stopped) return;
    onOffline();
    timer = setTimeout(connect, delay);
    delay = Math.min(delay * 2, 30000);
  }
  function connect() {
    try {
      const ws = new WebSocket(url);
      socket = ws;
      ws.binaryType = "arraybuffer";
      timer = setTimeout(disconnect, 10000);
      ws.onclose = () => {
        if (socket === ws) disconnect();
      };
      ws.onmessage = ({ data }) => {
        if (socket !== ws) return;
        if (!(data instanceof ArrayBuffer) || data.byteLength < 8) {
          disconnect();
          return;
        }
        clearTimeout(timer);
        timer = setTimeout(disconnect, 12000);
        delay = 1000;
        onFrame(
          new DataView(data).getBigUint64(0).toString(),
          data.byteLength > 8 ? new Blob([new Uint8Array(data, 8)], { type: "image/jpeg" }) : undefined,
        );
      };
    } catch {
      disconnect();
    }
  }
  connect();
  return () => {
    stopped = true;
    disconnect();
  };
}

export function openUserBrowser(roomID: string, url: string) {
  return request<BrowserControl>(browserPath(roomID), { method: "POST", json: { url, user_control: true } });
}
