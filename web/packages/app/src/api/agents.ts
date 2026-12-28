import { del, get, requestWithResponse, patch, post, put, requestText, type ApiError } from "@/api/client";
import { checkModelProvider } from "@/api/modelProviders";
import { BOT_TYPE_NOTIFICATION, MANAGER_AGENT_ID } from "@/shared/constants/agents";
import {
  isNotificationBotAgent,
  resolveRuntimeSelection,
  type AgentLike,
  type AgentProfileLike,
  type AgentProfileModelsResponse,
  type JSONRecord,
  type RuntimeKind,
  type RuntimeName,
} from "@/models/agents";
import type { WorkspaceFile, WorkspaceListing } from "@/models/workspace";

export type AgentProfileModelRequest = {
  agent_id?: string;
  model_provider_id?: string;
  api_key?: string;
  base_url?: string;
  headers?: JSONRecord;
  provider?: string;
};

export type FetchAgentsOptions = {
  silent?: boolean;
};

export type AgentInstructionsDocument = {
  instructions: string;
  effective: string;
};

export function fetchAgentInstructionsDocument(agentID: string): Promise<AgentInstructionsDocument> {
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/instructions`);
}

export type AgentMemorySource = { room_id: string; message_id: string };
export type AgentMemoryEntry = {
  id: string;
  kind: "preference" | "convention" | "fact";
  text: string;
  source?: AgentMemorySource;
  updated_at?: string;
};

export type AgentMemoryDocument = {
  available: boolean;
  enabled: boolean;
  ready: boolean;
  name: string;
  content: string;
  entries: AgentMemoryEntry[];
  revision: number;
  status: string;
  initialization?: string;
  last_error?: { message: string; operation: string; at: string };
};

export type AgentMemoryMarks = {
  available: boolean;
  enabled: boolean;
  revision?: number;
  sources?: AgentMemorySource[];
};

export type AgentMemoryChange = { agentID: string; document: AgentMemoryDocument };

export const agentMemoryChangedEvent = "csgclaw:agent-memory-changed";

function agentMemoryPath(agentID: string): string {
  return `api/v1/agents/${encodeURIComponent(agentID)}/memory`;
}

export function fetchAgentMemoryDocument(agentID: string): Promise<AgentMemoryDocument> {
  return get(agentMemoryPath(agentID));
}

export function fetchAgentMemoryMarks(agentID: string): Promise<AgentMemoryMarks> {
  return get(`${agentMemoryPath(agentID)}?view=marks`);
}

export async function updateAgentMemory(
  agentID: string,
  revision: number,
  change:
    | { enabled: boolean }
    | { entries: AgentMemoryEntry[] }
    | { content: string }
    | { retry_initialization: true }
    | { reset: true },
): Promise<AgentMemoryDocument> {
  const document = await put<AgentMemoryDocument>(agentMemoryPath(agentID), { revision, ...change });
  window.dispatchEvent(new CustomEvent<AgentMemoryChange>(agentMemoryChangedEvent, { detail: { agentID, document } }));
  return document;
}

export async function forgetAgentMemory(
  agentID: string,
  roomID: string,
  messageID: string,
): Promise<AgentMemoryDocument> {
  const document = await del<AgentMemoryDocument>(
    `${agentMemoryPath(agentID)}/sources/${encodeURIComponent(roomID)}/${encodeURIComponent(messageID)}`,
  );
  window.dispatchEvent(new CustomEvent<AgentMemoryChange>(agentMemoryChangedEvent, { detail: { agentID, document } }));
  return document;
}

export function updateAgentEffectiveInstructions(
  agentID: string,
  effective: string,
): Promise<AgentInstructionsDocument> {
  return put(`api/v1/agents/${encodeURIComponent(agentID)}/instructions`, { effective });
}

export type FetchAgentOptions = {
  cacheBust?: boolean;
};

export type FetchAgentLogsOptions = {
  lines?: number;
};

export type DeleteBotOptions = {
  deleteAgent?: boolean;
};

export type AgentMCPServersView = {
  agent_id?: string | null;
  runtime_kind?: string | null;
  servers?: JSONRecord | null;
};

export type AgentUpdatePayload = {
  display_name?: string;
  agent_profile?: JSONRecord;
  description?: string;
  field_mask?: string[];
  instructions?: string;
  skills?: string[];
  image?: string;
  model_config?: JSONRecord;
  mcpServers?: JSONRecord | null;
  name?: string;
  profile?: JSONRecord | string;
  runtime?: { name?: RuntimeName; sandbox_enabled?: boolean; options?: JSONRecord };
  role?: string;
  runtime_name?: RuntimeName;
  sandbox_enabled?: boolean;
  runtime_kind?: RuntimeKind;
  runtime_options?: JSONRecord;
  from_template?: string;
};

export type ParticipantLike = {
  agent_id?: string | null;
  channel?: string | null;
  channel_app_ref?: string | null;
  channel_user_kind?: string | null;
  channel_user_ref?: string | null;
  id?: string | null;
  lifecycle_status?: string | null;
  mentionable?: boolean | null;
  metadata?: JSONRecord | null;
  name?: string | null;
  type?: string | null;
  user_id?: string | null;
  user_name?: string | null;
};

export type HostDirectoryPickResult =
  | { status: "selected"; path: string }
  | { status: "canceled" }
  | { status: "unavailable" };

export type FeishuRegistration = {
  agent_id?: string;
  connect_url?: string;
  expires_at?: string;
  next_poll_seconds?: number;
  participant_id?: string;
  registration_id?: string;
  status?: string;
  user_code?: string;
};

export type FeishuRegistrationFinalizeResult = FeishuRegistration & {
  channel?: string;
  config_saved?: boolean;
  participant_type?: string;
  restart_error?: string;
  restart_status?: string;
  warnings?: string[];
};

function modelPayload(draft: AgentProfileModelRequest): AgentProfileModelRequest {
  return {
    agent_id: draft.agent_id,
    provider: draft.provider,
    base_url: draft.base_url,
    api_key: draft.api_key,
    headers: draft.headers,
  };
}

export function fetchManagerProfile(): Promise<AgentProfileLike> {
  return get(`api/v1/agents/${MANAGER_AGENT_ID}/profile`);
}

export function saveManagerProfileRequest(profile: JSONRecord): Promise<AgentProfileLike> {
  return put(`api/v1/agents/${MANAGER_AGENT_ID}/profile`, profile);
}

export async function fetchAgents(options: FetchAgentsOptions = {}): Promise<AgentLike[]> {
  void options;
  const [agents, notifications] = await Promise.all([
    get<AgentLike[]>("api/v1/agents?include_participants=true"),
    get<ParticipantLike[]>("api/v1/channels/csgclaw/participants?type=notification"),
  ]);
  return [
    ...(Array.isArray(agents) ? agents : []),
    ...(Array.isArray(notifications) ? notifications.map(participantToAgentLike) : []),
  ];
}

export function fetchAgent(agentID: string, options: FetchAgentOptions = {}): Promise<AgentLike> {
  const params = new URLSearchParams({ include_participants: "true" });
  if (options.cacheBust) {
    params.set("_", String(Date.now()));
  }
  return get(`api/v1/agents/${encodeURIComponent(agentID)}?${params.toString()}`);
}

export function fetchAgentLogsRequest(agentID: string, options: FetchAgentLogsOptions = {}): Promise<string> {
  const params = new URLSearchParams();
  const lines = Number(options.lines ?? 400);
  if (Number.isFinite(lines) && lines > 0) {
    params.set("lines", String(Math.floor(lines)));
  }
  return requestText(`api/v1/agents/${encodeURIComponent(agentID)}/logs?${params.toString()}`);
}

export function fetchAgentWorkspace(agentID: string, workspacePath = ""): Promise<WorkspaceListing> {
  const params = new URLSearchParams();
  if (workspacePath.trim()) {
    params.set("path", workspacePath.trim());
  }
  const query = params.toString();
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/workspace${query ? `?${query}` : ""}`);
}

export function fetchAgentWorkspaceFile(agentID: string, workspacePath: string): Promise<WorkspaceFile> {
  const params = new URLSearchParams({ path: workspacePath });
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/workspace/file?${params.toString()}`);
}

export function fetchAgentSkills(agentID: string, skillsPath = ""): Promise<WorkspaceListing> {
  const params = new URLSearchParams();
  if (skillsPath.trim()) {
    params.set("path", skillsPath.trim());
  }
  const query = params.toString();
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/skills${query ? `?${query}` : ""}`);
}

export type AgentSkillSummary = {
  id?: string;
  enabled?: boolean;
  name: string;
  description?: string;
  error?: string;
  source?: string;
  version?: string;
};

export function fetchAgentSkillSummaries(agentID: string, signal?: AbortSignal): Promise<AgentSkillSummary[]> {
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/skill-summaries`, { signal });
}

// Batch skill health for the agents overview: one request for every agent,
// returning only skills whose metadata failed to load.
export function fetchAgentSkillHealth(signal?: AbortSignal): Promise<Record<string, AgentSkillSummary[]>> {
  return get("api/v1/agents/skill-health", { signal });
}

export function fetchAgentSkillsFile(agentID: string, skillsPath: string): Promise<WorkspaceFile> {
  const params = new URLSearchParams({ path: skillsPath });
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/skills/file?${params.toString()}`);
}

export function fetchAgentMCPServers(agentID: string): Promise<AgentMCPServersView> {
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/mcp-servers`);
}

export function batchAddAgentMCPServersRequest(
  agentID: string,
  serverNames: string[],
  enabled?: boolean,
): Promise<AgentMCPServersView> {
  return post(`api/v1/agents/${encodeURIComponent(agentID)}/mcp-servers:batchAdd`, {
    names: serverNames,
    ...(enabled === undefined ? {} : { enabled }),
  });
}

export function batchDeleteAgentMCPServersRequest(
  agentID: string,
  serverNames: string[],
): Promise<AgentMCPServersView> {
  return post(`api/v1/agents/${encodeURIComponent(agentID)}/mcp-servers:batchDelete`, { names: serverNames });
}

export type AgentSkillInstallOptions = { replace?: boolean };

export function batchAddAgentSkillsRequest(
  agentID: string,
  skillNames: string[],
  options: AgentSkillInstallOptions = {},
): Promise<void> {
  return post(`api/v1/agents/${encodeURIComponent(agentID)}/skills:batchAdd`, {
    names: skillNames,
    ...(options.replace ? { replace: true } : {}),
  });
}

export function deleteAgentSkillRequest(agentID: string, skillName: string): Promise<void> {
  return del(
    `api/v1/agents/${encodeURIComponent(agentID)}/skills/${encodeURIComponent(String(skillName || "").trim())}`,
  );
}

export function createManagerAgentRequest(): Promise<AgentLike> {
  const payload = {
    id: MANAGER_AGENT_ID, // Legacy contract: id: "u-manager",
    replace: true,
    field_mask: ["id"],
  };
  return post("api/v1/agents", payload);
}

export function fetchAgentProfileDefaults(): Promise<AgentProfileLike> {
  return get("api/v1/agent-profile-defaults");
}

export function updateAgentProfileDefaults(payload: {
  kind: "agent" | "image" | "video" | "speech";
  provider_id: string;
  model_id: string;
}): Promise<AgentProfileLike> {
  return patch("api/v1/agent-profile-defaults", payload);
}

export function fetchAgentProfile(agentID: string): Promise<AgentProfileLike> {
  return get(`api/v1/agents/${encodeURIComponent(agentID)}/profile`);
}

export async function fetchAgentProfileModels(draft: AgentProfileModelRequest): Promise<AgentProfileModelsResponse> {
  const providerID = String(draft.model_provider_id || "").trim();
  if (providerID) {
    const result = await checkModelProvider(providerID);
    if (result.status !== "connected") {
      throw new Error(result.message || "Model provider check failed");
    }
    return { models: result.models ?? [], providerStatus: result.status };
  }
  return post("api/v1/agent-profiles/models", modelPayload(draft));
}

export function listServerDirectories(path: string, signal?: AbortSignal) {
  const params = new URLSearchParams({ path });
  return get<{ path: string; parent: string; directories: { name: string; path: string }[] }>(
    `api/v1/local/directories?${params}`,
    { signal },
  );
}

export async function pickHostDirectoryRequest(): Promise<HostDirectoryPickResult> {
  try {
    const response = await post<{ path?: string | null } | undefined>(
      "api/v1/local/directory-picker?local_client=1",
      {},
    );
    const path = String(response?.path ?? "");
    return path ? { status: "selected", path } : { status: "canceled" };
  } catch (error) {
    const status = Number((error as { status?: unknown })?.status ?? 0);
    if (status === 404 || status === 405 || status === 501 || status === 503) {
      return { status: "unavailable" };
    }
    throw error;
  }
}

export function generateAgentDescriptionRequest(agentID: string, locale: string): Promise<{ description: string }> {
  return post(`api/v1/agents/${encodeURIComponent(agentID)}/description:generate`, { locale });
}

export function updateAgentRequest(agentID: string, payload: AgentUpdatePayload): Promise<AgentLike> {
  const normalizedPayload = normalizeAgentPayload(payload);
  const fieldMask = Object.keys(normalizedPayload).filter(
    (key) => key !== "field_mask" && normalizedPayload[key as keyof AgentUpdatePayload] !== undefined,
  );
  return patch(`api/v1/agents/${encodeURIComponent(agentID)}`, {
    ...normalizedPayload,
    field_mask: fieldMask,
  });
}

function normalizeAgentPayload(payload: AgentUpdatePayload): AgentUpdatePayload {
  const normalized: AgentUpdatePayload = { ...payload };
  if (payload.agent_profile && typeof payload.agent_profile === "object") {
    normalized.model_config = payload.agent_profile;
    delete normalized.agent_profile;
  }
  if (payload.runtime_name || payload.sandbox_enabled !== undefined) {
    const runtimeSelection = resolveRuntimeSelection({
      runtime_kind: payload.runtime_kind,
      runtime_name: payload.runtime_name,
      sandbox_enabled: payload.sandbox_enabled ?? normalized.runtime?.sandbox_enabled,
    });
    normalized.runtime = {
      ...(normalized.runtime ?? {}),
      name: runtimeSelection.runtime_name,
      sandbox_enabled: runtimeSelection.sandbox_enabled,
    };
    delete normalized.runtime_name;
    delete normalized.sandbox_enabled;
    delete normalized.runtime_kind;
  }
  return normalized;
}

export type CreateBotPayload = AgentUpdatePayload & {
  type?: string;
};

export async function createBotRequest(payload: CreateBotPayload): Promise<AgentLike> {
  const runtimeSelection = resolveRuntimeSelection({
    runtime_kind: payload.runtime_kind,
    runtime_name: payload.runtime_name,
    sandbox_enabled: payload.sandbox_enabled,
  });
  const participant = await post<ParticipantLike>("api/v1/channels/csgclaw/participants", {
    name: payload.name,
    type: "agent",
    agent_binding: {
      mode: "create",
      agent: {
        name: payload.name,
        role: payload.role,
        description: payload.description,
        instructions: payload.instructions,
        skills: payload.skills,
        image: payload.image,
        runtime: {
          name: runtimeSelection.runtime_name,
          sandbox_enabled: runtimeSelection.sandbox_enabled,
          options: payload.runtime_options,
        },
        runtime_name: runtimeSelection.runtime_name,
        sandbox_enabled: runtimeSelection.sandbox_enabled,
        mcpServers: payload.mcpServers,
        from_template: payload.from_template,
        model_config: payload.agent_profile,
      },
    },
  });
  const skippedResources = Array.isArray(participant.metadata?.skipped_resources)
    ? participant.metadata.skipped_resources
    : [];
  if (!participant.agent_id) {
    return { ...participantToAgentLike(participant), skipped_resources: skippedResources };
  }
  const created = await fetchAgent(participant.agent_id);
  return { ...created, skipped_resources: skippedResources };
}

export async function createNotificationBotRequest(payload: CreateBotPayload): Promise<AgentLike> {
  const participant = await post<ParticipantLike>("api/v1/channels/csgclaw/participants", {
    name: payload.name,
    type: "notification",
    metadata: payload.runtime_options ?? {},
  });
  return participantToAgentLike(participant);
}

export function patchNotificationBotRequest(botID: string, payload: CreateBotPayload): Promise<AgentLike> {
  return patch<ParticipantLike>(`api/v1/channels/csgclaw/participants/${encodeURIComponent(botID)}`, {
    name: payload.name,
    metadata: payload.runtime_options ?? {},
  }).then(participantToAgentLike);
}

export function deleteAgentRequest(agentID: string): Promise<void> {
  return del(`api/v1/agents/${encodeURIComponent(agentID)}`);
}

export function deleteBotRequest(botID: string, options: DeleteBotOptions = {}): Promise<void> {
  const params = new URLSearchParams();
  if (options.deleteAgent) {
    params.set("delete_agent", "if_unreferenced");
  }
  const query = params.toString();
  return del(`api/v1/channels/csgclaw/participants/${encodeURIComponent(botID)}${query ? `?${query}` : ""}`);
}

export function deleteAgentLikeRequest(item: AgentLike): Promise<void> {
  const id = String(item.id ?? "").trim();
  if (!id) {
    return Promise.reject(new Error("agent id is required"));
  }
  return isNotificationBotAgent(item) ? deleteBotRequest(id) : deleteAgentRequest(id);
}

export function deleteFeishuParticipantRequest(participantID: string): Promise<void> {
  return del(`api/v1/channels/feishu/participants/${encodeURIComponent(participantID)}`);
}

export function runAgentActionRequest(agentID: string, action: string): Promise<AgentLike> {
  return post(`api/v1/agents/${encodeURIComponent(agentID)}/${action}`);
}

export async function startFeishuRegistrationRequest(agentID: string): Promise<FeishuRegistration> {
  try {
    return await post("api/v1/channels/feishu/registrations", { agent_id: agentID });
  } catch (error) {
    const pending = pendingFeishuRegistrationFromAPIError(error);
    if (pending) {
      return pending;
    }
    throw error;
  }
}

export function fetchFeishuRegistrationRequest(registrationID: string): Promise<FeishuRegistration> {
  return get(`api/v1/channels/feishu/registrations/${encodeURIComponent(registrationID)}`);
}

export function finalizeFeishuRegistrationRequest(registrationID: string): Promise<FeishuRegistrationFinalizeResult> {
  return post(`api/v1/channels/feishu/registrations/${encodeURIComponent(registrationID)}:finalize`, {});
}

function pendingFeishuRegistrationFromAPIError(error: unknown): FeishuRegistration | null {
  const apiError = error as ApiError | null;
  if (!apiError || apiError.status !== 409) {
    return null;
  }
  try {
    const parsed = JSON.parse(apiError.message) as Partial<FeishuRegistration>;
    if (
      parsed &&
      typeof parsed === "object" &&
      String(parsed.registration_id || "").trim() &&
      String(parsed.status || "").trim() === "pending"
    ) {
      return parsed as FeishuRegistration;
    }
  } catch {
    return null;
  }
  return null;
}

function participantToAgentLike(participant: ParticipantLike): AgentLike {
  const metadata = participant.metadata ?? {};
  return {
    id: participant.id,
    name: participant.name,
    type: participant.type === "notification" ? BOT_TYPE_NOTIFICATION : participant.type,
    bot_type: participant.type === "notification" ? BOT_TYPE_NOTIFICATION : participant.type,
    available: participant.lifecycle_status === "active",
    runtime_options: metadata,
    notification_profile: metadata,
    notifier_profile: metadata,
    status: participant.lifecycle_status,
    user_id: participant.user_id,
    user_name: participant.user_name,
  };
}

export type AgentResourceKind = "skill" | "mcp";
export type AgentResourceEnabledResult = {
  id?: string;
  agent_id: string;
  resource_version: string;
  name: string;
  enabled: boolean;
  runtime_kind: string;
  runtime_state: string;
  restart_required: boolean;
};

export async function setAgentResourceEnabled(
  agentID: string,
  kind: AgentResourceKind,
  name: string,
  enabled: boolean,
): Promise<AgentResourceEnabledResult> {
  const base = `api/v1/agents/${encodeURIComponent(agentID)}`;
  const list = kind === "skill" ? "skill-summaries" : "mcp-servers";
  const { headers } = await requestWithResponse<unknown>(`${base}/${list}?pagination=page&page=1&per=1`);
  const etag = headers.get("ETag");
  if (!etag)
    throw {
      status: 409,
      code: "resource_version_conflict",
      message: "Agent resource version is unavailable",
    } satisfies ApiError;
  const resourceVersion: unknown = JSON.parse(etag);
  if (typeof resourceVersion !== "string") throw new Error("Invalid resource version");
  const resource = kind === "skill" ? "skills" : "mcp-servers";
  return put(`${base}/${resource}/${encodeURIComponent(name)}/enabled`, { enabled, resource_version: resourceVersion });
}

export function fetchNotificationParticipants(): Promise<ParticipantLike[]> {
  return get("api/v1/channels/csgclaw/participants?type=notification");
}

export function createNotificationSourceRequest(payload: { name?: string }): Promise<ParticipantLike> {
  return post("api/v1/channels/csgclaw/participants", { type: "notification", ...payload });
}

export function deleteNotificationSourceRequest(participantID: string): Promise<void> {
  return del(`api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}`);
}

export function updateNotificationParticipantRequest(
  participantID: string,
  payload: { name?: string; metadata: JSONRecord },
): Promise<ParticipantLike> {
  return patch(`api/v1/channels/csgclaw/participants/${encodeURIComponent(participantID)}`, payload);
}

export type AgentArchiveImpact = {
  teams: number;
  rooms: number;
  spaces: number;
  direct_chats: number;
  scheduled_tasks: number;
};
export function fetchAgentArchiveImpact(id: string): Promise<AgentArchiveImpact> {
  return get(`api/v1/agents/${encodeURIComponent(id)}/archive-impact`);
}
export function archiveAgent(id: string): Promise<AgentLike> {
  return post(`api/v1/agents/${encodeURIComponent(id)}/archive`, {});
}
export function restoreAgent(id: string): Promise<AgentLike> {
  return post(`api/v1/agents/${encodeURIComponent(id)}/restore`, {});
}
export function fetchArchivedAgents(): Promise<AgentLike[]> {
  return get("api/v1/agents?archived=true&include_participants=true");
}
export function permanentlyDeleteAgent(id: string, name: string): Promise<void> {
  return del(`api/v1/agents/${encodeURIComponent(id)}`, { json: { name } });
}

export type AgentToolControl = {
  requires_authorization?: boolean;
  id: string;
  group: "builtin" | "platform" | "browser";
  tools?: string[];
  enabled: boolean;
};

export type AgentToolControls = {
  can_manage_desktop_permissions?: boolean;
  fixed_tools?: string[];
  drive_id?: string;
  tools: AgentToolControl[];
  resource_version: string;
  restart_required: boolean;
  restart_retry_available?: boolean;
};

export async function fetchAgentToolControls(agentID: string, signal?: AbortSignal): Promise<AgentToolControls> {
  return validateAgentToolControls(await get(`api/v1/agents/${encodeURIComponent(agentID)}/tools`, { signal }));
}

export async function updateAgentToolControls(
  agentID: string,
  resourceVersion: string,
  states: Record<string, boolean>,
  driveID?: string,
  authorize?: string,
): Promise<AgentToolControls> {
  return validateAgentToolControls(
    await put(`api/v1/agents/${encodeURIComponent(agentID)}/tools`, {
      resource_version: resourceVersion,
      states,
      drive_id: driveID,
      authorize,
    }),
  );
}

function validateAgentToolControls(result: AgentToolControls): AgentToolControls {
  if (!Array.isArray(result?.tools) || typeof result.resource_version !== "string") {
    throw new Error("Invalid agent tools response");
  }
  return result;
}
