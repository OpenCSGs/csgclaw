import type { CloudChatResponse, CloudChatTurn } from "@/models/cloudChat";
import { cloudAgentAvatar, type CloudAgent } from "@/models/cloudAgents";
import { del, get, post } from "@/api/client";

export type AgenticHubConnectionSettings = {
  execution_mode: "standard" | "read_only";
  keep_awake: boolean;
};

export type RelayPublicationStatus = {
  configured: boolean;
  binding_mismatch?: boolean;
  personal?: AgenticHubConnectionSettings;
  keep_awake_supported?: boolean;
  keep_awake_active?: boolean;
  site?: string;
  endpoint: string;
  published: boolean;
  publishing?: boolean;
  pending?: boolean;
  removing?: boolean;
  can_unpublish?: boolean;
  agent?: { id: string; status: string; busy: boolean };
  error?: string;
};
export type RelaySiteCheck = {
  site?: string;
  result: "available" | "missing" | "login" | "denied" | "unknown";
};
export const fetchRelayBinding = (signal: AbortSignal): Promise<{ bound: boolean }> =>
  get("api/v1/relay/site-check?binding_only=true", { signal });

export const checkRelaySite = (signal: AbortSignal): Promise<RelaySiteCheck> =>
  get("api/v1/relay/site-check", { signal });

const path = (id: string) => `api/v1/agents/${encodeURIComponent(id)}/relay`;
export const fetchRelayPublication = (id: string): Promise<RelayPublicationStatus> => get(path(id));
export const publishRelayAgent = (
  id: string,
  settings?: AgenticHubConnectionSettings,
): Promise<RelayPublicationStatus> => post(path(id), { audience: "self", ...settings });
export const unpublishRelayAgent = (id: string): Promise<RelayPublicationStatus> => del(path(id));

export type RelayCatalogEntry = {
  cloud_read_available?: boolean;
  relay_resource_query?: boolean;
  recommended?: boolean;
  type?: string;
  source?: "platform" | "external";
  creator_name?: string;
  model_id?: string;
  template_repo_path?: string;
  owned_by_current_user?: boolean;
  relay_url: string;
  connection_id: string;
  avatar?: string;
  agent: {
    id: string;
    name: string;
    description: string;
    owner_id: string;
    publisher_id: string;
    source_agent_id: string;
    visibility: "public" | "private";
    status: string;
    last_seen_at: string | null;
  };
};

export type RelayCatalogTarget = { agent_id: string; connection_id: string };

export async function fetchRelayCatalog(
  signal?: AbortSignal,
  target?: RelayCatalogTarget,
  probeIDs?: readonly string[],
): Promise<CloudAgent[]> {
  const params = new URLSearchParams();
  if (target) {
    params.set("agent_id", target.agent_id);
    params.set("connection_id", target.connection_id);
  } else if (probeIDs) {
    params.set("probe", probeIDs.length ? "selected" : "none");
    for (const id of probeIDs) params.append("agent_ids", id);
  }
  const query = params.size ? `?${params}` : "";
  const result = await get<{ data: RelayCatalogEntry[] }>(`api/v1/relay/agents${query}`, { signal });
  return result.data.map((entry) => ({
    id: entry.agent.id,
    cloudReadAvailable: entry.cloud_read_available === true,
    relayResourceQuery: entry.relay_resource_query || undefined,
    relayURL: entry.relay_url,
    connectionID: entry.connection_id,
    name: entry.agent.name,
    description: entry.agent.description,
    owner: entry.agent.owner_id,
    creatorName: entry.creator_name?.trim(),
    modelID: entry.model_id?.trim(),
    templateRepoPath: entry.template_repo_path?.trim(),
    recommended: entry.recommended === true,
    ownedByCurrentUser: entry.owned_by_current_user === true,
    publisher: entry.source === "platform" ? "Agentichub" : "CSGClaw",
    sourceAgentID: entry.agent.source_agent_id,
    visibility: entry.agent.visibility,
    status: entry.agent.status === "online" ? "online" : "offline",
    lastSeenAt: entry.agent.last_seen_at,
    type: entry.type,
    avatar: cloudAgentAvatar(entry.type, entry.avatar),
  }));
}

export type { CloudChatResponse, CloudChatTurn } from "@/models/cloudChat";
export async function fetchCloudAgentTemplate(agent: CloudAgent, signal: AbortSignal) {
  const query = new URLSearchParams({ connection_id: agent.connectionID });
  const result = await get<{ data: { repo_path: string } | null }>(
    `api/v1/relay/agents/${encodeURIComponent(agent.id)}/template?${query}`,
    { signal },
  );
  return result.data;
}

export function sendCloudAgentMessage(agent: CloudAgent, turn: CloudChatTurn): Promise<CloudChatResponse> {
  return post(`api/v1/relay/agents/${encodeURIComponent(agent.id)}/responses`, {
    connection_id: agent.connectionID,
    key: turn.key,
    input: turn.input,
    previous_response_id: turn.previousResponseID || undefined,
  });
}
export function fetchCloudAgentResponse(agent: CloudAgent, id: string): Promise<CloudChatResponse> {
  return get(
    `api/v1/relay/agents/${encodeURIComponent(agent.id)}/responses/${encodeURIComponent(id)}?${new URLSearchParams({ connection_id: agent.connectionID })}`,
  );
}

export type CloudProfile = {
  provider?: string;
  id: string;
  name: string;
  description: string;
  instructions: string;
  runtime: string;
  model: string;
};
export function fetchCloudProfile(agent: Pick<CloudAgent, "id" | "connectionID">, signal?: AbortSignal) {
  const query = new URLSearchParams({ connection_id: agent.connectionID });
  return get<CloudProfile>(`api/v1/relay/agents/${encodeURIComponent(agent.id)}/profile?${query}`, { signal });
}
