import { del, get, patch, post, put } from "@/api/client";
import type { IMConversation } from "@/models/conversations";

export type ScionRegistryAgent = {
  agent_id: string;
  canonical_name: string;
  display_name: string;
  namespace: string;
  visibility?: "private" | "internal" | "public";
  created_by: string;
  description: string;
  local_id?: string;
  avatar?: string;
  favorite: boolean;
  capacity: { online_workers: number; schedulable_slots: number };
  intake: { state: string };
  repo_scope_policy: { mode: string; repos?: { repo: string }[] };
  version_detail: { skills?: { id: string; name: string }[] };
};

export type ScionRemoteMember = { id: string; agent_id: string; name: string; created_by: string };
export type ScionRemoteTask = {
  task_id?: string;
  member_id: string;
  state: string;
  path?: string;
  paths?: string[];
  revision: string;
  commit?: string;
  review?: number;
};

export type ScionSettings = {
  namespace: string;
  repo_scope_mode: "selected_repos" | "namespace_all" | "no_repo";
  repos: string[];
};
export type ScionPublication = {
  owner: string;
  registered: boolean;
  enabled: boolean;
  running: boolean;
  agent?: ScionRegistryAgent;
  repo_scope_mode?: ScionSettings["repo_scope_mode"];
  repos?: string[];
};

const publicationPath = (id: string) => "/api/v1/agents/" + encodeURIComponent(id) + "/scion/publication";
const roomPath = (id: string) => "/api/v1/rooms/" + encodeURIComponent(id) + "/scion/";

export function listScionAgents(repository: string, signal: AbortSignal) {
  const query = repository ? "?" + new URLSearchParams({ repository }) : "";
  return get<{ agents: ScionRegistryAgent[]; owner: string }>("/api/v1/connectors/scion/agents" + query, {
    signal,
    cache: "no-store",
  });
}
export function setScionFavorite(id: string, favorite: boolean) {
  return put<void>("/api/v1/connectors/scion/agents/" + encodeURIComponent(id) + "/favorite", { favorite });
}
export function scionNamespaces(signal: AbortSignal) {
  return get<{ namespaces: string[] }>("/api/v1/connectors/scion/namespaces", { signal, cache: "no-store" });
}
export function scionPublication(id: string, signal: AbortSignal) {
  return get<ScionPublication>(publicationPath(id), { signal, cache: "no-store" });
}
export function changeScionPublication(id: string, change: ScionSettings | { enabled: boolean } | "disconnect") {
  if (change === "disconnect") return del<ScionPublication>(publicationPath(id));
  if ("enabled" in change) return patch<ScionPublication>(publicationPath(id), change);
  return put<ScionPublication>(publicationPath(id), change);
}
export function changeScionMember(room: string, agent_id: string, remove: boolean) {
  return post<IMConversation>(roomPath(room) + "remote-members", { agent_id, remove });
}
export function changeScionTask(
  room: string,
  number: number,
  request: { operation: "cancel" } | { operation: "dispatch"; member_id: string; path?: string; epic?: number },
) {
  return post<ScionRemoteTask>(roomPath(room) + "remote-tasks", { ...request, number });
}
