import { createHash } from "node:crypto";
import type {
  BrowserBounds,
  DesktopBrowserRequest,
} from "../shared/desktopBrowser.types";

export function browserURL(value: unknown, appOrigin: string): string {
  if (typeof value !== "string") throw new Error("Browser URL is invalid.");
  const url = new URL(value);
  if (
    !["http:", "https:"].includes(url.protocol) ||
    url.username ||
    url.password ||
    url.origin === appOrigin
  ) {
    throw new Error("Browser URL must be an independent HTTP or HTTPS page.");
  }
  return url.href;
}

export function parseBrowserRequest(value: unknown): DesktopBrowserRequest {
  if (!value || typeof value !== "object")
    throw new Error("Browser request is invalid.");
  const request = value as DesktopBrowserRequest;
  if (typeof request.id !== "string" || !request.id || request.id.length > 256)
    throw new Error("Browser identity is invalid.");
  if (request.action === "previewHTML") {
    if (typeof request.html !== "string" || typeof request.sourceKey !== "string" || !request.sourceKey || request.sourceKey.length > 16384)
      throw new Error("HTML preview content is invalid.");
  } else if (request.action === "navigate") {
    if (typeof request.url !== "string")
      throw new Error("Browser navigation is invalid.");
  } else if (request.action === "sync") {
    if (
      typeof request.url !== "string" ||
      typeof request.visible !== "boolean" ||
      (request.adoptOnly !== undefined && typeof request.adoptOnly !== "boolean") ||
      !request.bounds ||
      ![
        request.bounds.x,
        request.bounds.y,
        request.bounds.width,
        request.bounds.height,
      ].every(Number.isFinite) ||
      request.bounds.width < 0 ||
      request.bounds.height < 0
    )
      throw new Error("Browser layout is invalid.");
  } else if (!["reload", "back", "forward", "close", "releaseHTML"].includes(request.action))
    throw new Error("Browser action is invalid.");
  return request;
}

export function clipBrowserBounds(
  bounds: BrowserBounds,
  width: number,
  height: number,
): BrowserBounds {
  const x = Math.max(0, Math.min(width, Math.round(bounds.x)));
  const y = Math.max(0, Math.min(height, Math.round(bounds.y)));
  return {
    x,
    y,
    width: Math.max(
      0,
      Math.min(width - x, Math.round(bounds.x + bounds.width) - x),
    ),
    height: Math.max(
      0,
      Math.min(height - y, Math.round(bounds.y + bounds.height) - y),
    ),
  };
}

// In-memory partitions retain a file's storage across refreshes and reopened
// views without exposing it to other files or the ordinary browser session.
export function htmlPreviewPartition(appOrigin: string, sourceKey: string): string {
  return `csgclaw-html-preview:${createHash("sha256").update(JSON.stringify([appOrigin, sourceKey])).digest("hex")}`;
}

// Ephemeral in-memory partition for one Agent browser session. Omitting the
// `persist:` prefix keeps cookies and storage off disk, and combining the
// session id with a monotonic instance number guarantees isolation across
// rooms and across close/reopen cycles.
export function agentBrowserPartition(id: string, instance: number): string {
  return `csgclaw-agent-browser:${id}:${instance}`;
}

// Only loopback HTTP proxies started by the local Go sidecar are accepted for
// Agent browser sessions.
export function loopbackProxyURL(value: unknown): string {
  if (typeof value !== "string" || value.length === 0 || value.length > 256)
    throw new Error("Browser proxy URL must be a loopback http://127.0.0.1:<port> URL.");
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    throw new Error("Browser proxy URL must be a loopback http://127.0.0.1:<port> URL.");
  }
  const port = Number(parsed.port);
  if (
    parsed.protocol !== "http:" ||
    parsed.hostname !== "127.0.0.1" ||
    !Number.isInteger(port) ||
    port < 1 ||
    port > 65535 ||
    parsed.username ||
    parsed.password ||
    (parsed.pathname !== "/" && parsed.pathname !== "") ||
    parsed.search ||
    parsed.hash
  ) {
    throw new Error("Browser proxy URL must be a loopback http://127.0.0.1:<port> URL.");
  }
  return `http://127.0.0.1:${port}`;
}
