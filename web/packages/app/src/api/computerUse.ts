import { apiErrorFromResponse, request, resolveRequestPath } from "./client";

export type DesktopState = { shared: boolean; controlled: boolean; share_id?: string; window_id?: number };
export type DesktopWindow = { id: number; title: string; selection: string };
export type DesktopCommand = {
  // approval_id ties an in-chat card click to the request the server issued.
  approval_id?: string;
  action: string;
  window_id?: number;
  window_selection?: string;
  frame_revision?: number;
  x?: number;
  y?: number;
  to_x?: number;
  to_y?: number;
  button?: string;
  keys?: string[];
  text?: string;
};

const path = (room: string) => `/api/v1/rooms/${encodeURIComponent(room)}/computer-use`;

function headers(token = "", share = "") {
  return { "X-CSGClaw-Desktop-Control": token, "X-CSGClaw-Desktop-Share": share };
}

export function desktopAvailable(room: string, signal: AbortSignal) {
  return request<{ enabled: boolean }>(path(room), { signal });
}

export function desktopCommand<T = DesktopState>(room: string, command: DesktopCommand, token = "", share = "") {
  return request<T>(path(room), {
    method: "POST",
    headers: headers(token, share),
    json: command,
    signal: AbortSignal.timeout(12_000),
  });
}

export async function desktopFrame(room: string, token: string, share: string, signal: AbortSignal) {
  const frame = await fetch(resolveRequestPath(path(room) + "?frame=1"), {
    headers: headers(token, share),
    cache: "no-store",
    signal: AbortSignal.any([signal, AbortSignal.timeout(12_000)]),
  });
  if (!frame.ok) throw await apiErrorFromResponse(frame);
  return {
    blob: await frame.blob(),
    revision: Number(frame.headers.get("X-CSGClaw-Desktop-Frame")),
    userControlled: frame.headers.get("X-CSGClaw-Desktop-User-Controlled") === "true",
  };
}
