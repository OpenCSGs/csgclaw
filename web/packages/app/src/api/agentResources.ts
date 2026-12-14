import { parseCloudResourceScope } from "@/models/cloudResourceScope";
import { get } from "@/api/client";
import type { AgentSkillSummary } from "@/api/agents";
import type { JSONRecord } from "@/models/agents";
import type { MCPServer } from "@/models/mcp";
import { mcpServerDescription } from "@/models/mcp";
import { slashShorthandCandidate } from "@/models/slashCommands";

export type ResourceBatch<T> = {
  items: T[];
  total: number;
  list_revision: string;
  next_cursor?: string;
  has_more: boolean;
};
export type ResourceRequest = { search?: string; enabled?: boolean; exclude?: readonly string[] };

export function fetchAgentSkillBatch(
  agentID: string,
  cursor: string,
  request: ResourceRequest = {},
  signal?: AbortSignal,
) {
  return get<ResourceBatch<AgentSkillSummary>>(batchPath(agentID, "skill-summaries", cursor, request), { signal });
}

export async function fetchAgentMCPBatch(
  agentID: string,
  cursor: string,
  signal?: AbortSignal,
  kind?: "mcp" | "knowledge",
): Promise<ResourceBatch<MCPServer>> {
  const result = await get<ResourceBatch<{ name: string; config: JSONRecord }>>(
    `${batchPath(agentID, "mcp-servers", cursor)}${kind ? `&kind=${kind}` : ""}`,
    { signal },
  );
  return {
    ...result,
    items: result.items.map((item) => ({ ...item, description: mcpServerDescription(item.config) })),
  };
}

function batchPath(agentID: string, resource: string, cursor: string, request: ResourceRequest = {}) {
  const params = new URLSearchParams({ pagination: "cursor", limit: "20" });
  if (cursor) params.set("cursor", cursor);
  if (request.search) params.set("search", request.search);
  if (request.enabled !== undefined) params.set("enabled", String(request.enabled));
  for (const name of request.exclude ?? []) params.append("exclude", name);
  const cloud = parseCloudResourceScope(agentID);
  if (cloud && resource === "resources") {
    params.set("connection_id", cloud.connectionID);
    return `api/v1/relay/agents/${encodeURIComponent(cloud.agentID)}/resources?${params}`;
  }
  return `api/v1/agents/${encodeURIComponent(agentID)}/${resource}?${params}`;
}

export function fetchConversationResourceBatch(
  agentID: string,
  type: import("@/models/conversationResources").ResourceType,
  cursor: string,
  request: ResourceRequest = {},
  signal?: AbortSignal,
) {
  return get<ResourceBatch<import("@/models/conversationResources").AgentResourceSummary>>(
    `${batchPath(agentID, "resources", cursor, request)}&type=${type}`,
    { signal },
  );
}

export async function matchAgentSkillShorthand(content: string, agentID: string, unified: boolean): Promise<string> {
  const candidate = slashShorthandCandidate(content);
  if (!agentID || candidate?.name !== "use-skill") return "";

  const request = { search: candidate.arg, enabled: true };
  let cursor = "";
  do {
    const page = unified
      ? await fetchConversationResourceBatch(agentID, "skill", cursor, request)
      : await fetchAgentSkillBatch(agentID, cursor, request);
    if (page.items.some((skill) => (skill.id ?? skill.name) === candidate.arg && skill.enabled !== false)) {
      return candidate.arg;
    }
    cursor = page.has_more ? (page.next_cursor ?? "") : "";
  } while (cursor);
  return "";
}
