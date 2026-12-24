import { apiErrorFromResponse, post, resolveRequestPath } from "./client";

export const downloadPartSize = 8 * 1024 * 1024;

export type DownloadSession = { driveID: string; id: string; version?: string };
type State = { version: string; size: number; preparing: boolean; prepared: number };

function url({ driveID, id }: DownloadSession, action: string) {
  if (!/^[0-9a-f]{32}$/.test(id)) throw new Error("Invalid download ID");
  return "api/v1/local/drive/files/downloads/" + id + "/" + action + "?" + new URLSearchParams({ drive_id: driveID });
}

async function state(response: Promise<State>) {
  const result = await response;
  if (
    !/^[0-9a-f]{64}$/.test(result.version) ||
    !Number.isSafeInteger(result.size) ||
    result.size < 0 ||
    !Number.isSafeInteger(result.prepared) ||
    result.prepared < 0 ||
    result.prepared > result.size ||
    typeof result.preparing !== "boolean"
  )
    throw { code: "drive_file_transfer_failed" };
  return result;
}

export function startDownload(session: DownloadSession, path: string, is_dir: boolean, signal: AbortSignal) {
  return state(post<State>(url(session, "start"), { path, is_dir, version: session.version }, { signal }));
}

function version(session: DownloadSession) {
  return '"' + session.version + '"';
}

export function prepareDownload(session: DownloadSession, signal: AbortSignal) {
  return state(post<State>(url(session, "prepare"), undefined, { signal, headers: { "If-Match": version(session) } }));
}

export async function readDownloadPart(
  session: DownloadSession,
  offset: number,
  size: number,
  signal: AbortSignal,
  onProgress?: (received: Uint8Array) => void,
) {
  const end = Math.min(offset + downloadPartSize, size) - 1;
  const response = await fetch(resolveRequestPath(url(session, "part")), {
    signal,
    headers: { Range: "bytes=" + offset + "-" + end, "If-Match": version(session) },
  });
  if (!response.ok) throw await apiErrorFromResponse(response);
  if (
    response.status !== 206 ||
    response.headers.get("ETag") !== version(session) ||
    response.headers.get("Content-Range") !== "bytes " + offset + "-" + end + "/" + size ||
    Number(response.headers.get("Content-Length")) !== end - offset + 1
  ) {
    await response.body?.cancel();
    throw { code: "drive_download_changed" };
  }
  const reader = response.body?.getReader();
  if (!reader) throw { code: "drive_file_transfer_failed", status: 0 };
  const bytes = new Uint8Array(end - offset + 1);
  let used = 0;
  let nextReport = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      signal.throwIfAborted();
      if (done) break;
      if (used + value.byteLength > bytes.length) {
        await reader.cancel().catch(() => {});
        throw { code: "drive_download_changed" };
      }
      bytes.set(value, used);
      used += value.byteLength;
      // Report the first bytes immediately and cap subsequent renders at 10 Hz.
      const now = performance.now();
      if (used > 0 && used < bytes.length && now >= nextReport) {
        onProgress?.(bytes.subarray(0, used));
        nextReport = now + 100;
      }
    }
  } finally {
    reader.releaseLock();
  }
  if (used !== bytes.length) throw { code: "drive_file_transfer_failed", status: 0 };
  return bytes.buffer;
}

export function releaseDownload(session: DownloadSession) {
  return post<void>(url(session, "cancel"), undefined, { keepalive: true });
}
