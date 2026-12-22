import { apiErrorFromResponse, request, resolveRequestPath } from "./client";

export type DesktopState = {
  shared: boolean;
  input_allowed?: boolean;
  app?: string;
  agent_name?: string;
  saved_permission?: boolean;
  operating?: boolean;
  idle_warning?: boolean;
  share_id?: string;
  window_id?: number;
};
export type DesktopWindow = { id: number; title: string; app?: string; selection: string };
export type DesktopCommand = {
  // approval_id ties an in-chat card click to the request the server issued.
  approval_id?: string;
  remember?: boolean;
  match_windows?: boolean;
  action: string;
  window_id?: number;
  window_selection?: string;
};

const path = (room: string) => `/api/v1/rooms/${encodeURIComponent(room)}/computer-use`;

function headers(share = "") {
  return { "X-CSGClaw-Desktop-Share": share };
}

export function desktopAvailable(room: string, signal: AbortSignal) {
  return request<{ enabled: boolean; state?: DesktopState; can_remember?: boolean }>(path(room), { signal });
}

export function desktopCommand<T = DesktopState>(room: string, command: DesktopCommand, share = "") {
  return request<T>(path(room), {
    method: "POST",
    headers: headers(share),
    json: command,
    signal: AbortSignal.timeout(12_000),
  });
}

type DesktopAction = { action: string; at: number; windowID?: number; point?: [number, number]; failure?: string };
export type AgentPreview = {
  revision: number;
  capturedAt: number;
  windowID: number;
  app?: string;
  warning?: "screen" | "click";
  marker?: DesktopAction;
  running?: DesktopAction;
  actions: DesktopAction[] | null;
};

export async function desktopAgentView(room: string, share: string, since: number, signal: AbortSignal) {
  const response = await fetch(resolveRequestPath(path(room) + "?frame=1&view=agent&since=" + since), {
    headers: headers(share),
    cache: "no-store",
    signal: AbortSignal.any([signal, AbortSignal.timeout(12_000)]),
  });
  if (!response.ok) throw await apiErrorFromResponse(response);
  const metadata = response.headers.get("X-CSGClaw-Agent-Preview");
  if (!metadata) throw new Error("Missing agent preview");
  const preview = JSON.parse(metadata) as AgentPreview;
  if (preview.app) preview.app = decodeURIComponent(preview.app);
  return { preview, image: response.status === 204 ? null : await response.blob() };
}

export type DesktopPermission = { room: string; title: string; app: string; match_windows?: boolean };
export function desktopPermissions(agent: string, remove?: DesktopPermission) {
  return request<DesktopPermission[]>(
    `/api/v1/agents/${encodeURIComponent(agent)}/desktop-permissions`,
    remove ? { method: "POST", json: { room: remove.room, app: remove.app } } : {},
  );
}
