import { del, get, post, put } from "@/api/client";
import type { HubTemplate, HubWorkspaceFile, HubWorkspaceListing } from "@/models/hubWorkspace";

const HUB_TEMPLATES_PATH = "/api/v1/hub/templates";
const HUB_TEMPLATE_ESCAPE = "~";
const HUB_TEMPLATE_NAMESPACE_SEPARATOR = "~s~";

export type AgentTemplatePublishTarget = "local" | "official";

type PublishAgentTemplatePayload = {
  agent_id: string;
  commit_message?: string;
  registry: AgentTemplatePublishTarget;
  name: string;
  display_name?: string;
  avatar?: string;
  replace_template_id?: string;
  description: string;
  include_memory?: boolean;
};

export function fetchHubTemplates(scope?: "local" | "remote", officialAndOwned = false): Promise<HubTemplate[]> {
  const group = scope === "remote" && officialAndOwned ? "&group=official-and-owned" : "";
  return get<HubTemplate[]>(scope ? `${HUB_TEMPLATES_PATH}?scope=${scope}${group}` : HUB_TEMPLATES_PATH);
}

export function fetchHubTemplate(templateID: string): Promise<HubTemplate> {
  return get<HubTemplate>(hubTemplatePath(templateID));
}

export function interpretHubTemplate(
  templateID: string,
  locale: string,
  signal: AbortSignal,
): Promise<{ description: string }> {
  return post(`${hubTemplatePath(templateID)}/description:interpret`, { locale }, { signal });
}

export function fetchHubWorkspace(templateID: string, workspacePath = ""): Promise<HubWorkspaceListing> {
  const query = workspacePath ? `?path=${encodeURIComponent(workspacePath)}` : "";
  return get<HubWorkspaceListing>(`${hubTemplatePath(templateID)}/workspace${query}`);
}

export function fetchHubWorkspaceFile(templateID: string, workspacePath: string): Promise<HubWorkspaceFile> {
  return get<HubWorkspaceFile>(
    `${hubTemplatePath(templateID)}/workspace/file?path=${encodeURIComponent(workspacePath)}`,
  );
}

export function updateHubWorkspaceFile(
  templateID: string,
  workspacePath: string,
  content: string,
): Promise<HubWorkspaceFile> {
  return put(`${hubTemplatePath(templateID)}/workspace/file?path=${encodeURIComponent(workspacePath)}`, { content });
}

export function publishAgentTemplateRequest(
  agentID: string,
  registry: AgentTemplatePublishTarget,
  name: string,
  description: string,
  includeMemory = false,
  displayName = "",
  avatar = "",
  replaceTemplateID = "",
  commitMessage = "",
): Promise<HubTemplate> {
  const payload: PublishAgentTemplatePayload = {
    agent_id: agentID,
    ...(commitMessage.trim() ? { commit_message: commitMessage.trim() } : {}),
    registry,
    name,
    ...(displayName.trim() ? { display_name: displayName.trim() } : { display_name: name }),
    description,
    ...(registry === "local" && avatar ? { avatar } : {}),
    ...(registry === "local" && replaceTemplateID ? { replace_template_id: replaceTemplateID } : {}),
    ...(includeMemory ? { include_memory: true } : {}),
  };
  return post<HubTemplate>(HUB_TEMPLATES_PATH, payload);
}

export function saveTeamTemplateRequest(
  teamID: string,
  name: string,
  displayName: string,
  description: string,
): Promise<HubTemplate> {
  return post<HubTemplate>(HUB_TEMPLATES_PATH, {
    team_id: teamID,
    registry: "local",
    name,
    display_name: displayName,
    description,
  });
}

export function publishHubTemplateToCommunityRequest(
  templateID: string,
  includeMemory = false,
  expectedRevision?: number,
): Promise<HubTemplate> {
  return post<HubTemplate>(HUB_TEMPLATES_PATH, {
    template_id: templateID,
    ...(expectedRevision !== undefined ? { expected_revision: expectedRevision } : {}),
    registry: "official",
    ...(includeMemory ? { include_memory: true } : {}),
  });
}

export function deleteHubTemplateRequest(templateID: string): Promise<void> {
  return del(hubTemplatePath(templateID));
}

function hubTemplatePath(templateID: string): string {
  const routeID = String(templateID || "")
    .trim()
    .replaceAll(HUB_TEMPLATE_ESCAPE, HUB_TEMPLATE_ESCAPE.repeat(2))
    .replaceAll("/", HUB_TEMPLATE_NAMESPACE_SEPARATOR);
  return `${HUB_TEMPLATES_PATH}/${encodeURIComponent(routeID)}`;
}

export type TemplateVersion = {
  name?: string;
  description?: string;
  runtime_kind?: string;
  revision: number;
  message?: string;
  author?: { id?: string; name?: string };
  created_at: string;
  restored_from?: number;
};

export function fetchTemplateVersions(id: string): Promise<TemplateVersion[]> {
  return get(`${hubTemplatePath(id)}/versions`);
}
export function fetchTemplateVersionWorkspace(id: string, revision: number, path = ""): Promise<HubWorkspaceListing> {
  return get(`${hubTemplatePath(id)}/versions/${revision}?path=${encodeURIComponent(path)}`);
}
export function fetchTemplateVersionFile(id: string, revision: number, path: string): Promise<HubWorkspaceFile> {
  return get(`${hubTemplatePath(id)}/versions/${revision}?file=true&path=${encodeURIComponent(path)}`);
}
export function restoreTemplateVersion(id: string, revision: number, message = ""): Promise<HubTemplate> {
  return post(`${hubTemplatePath(id)}/versions/${revision}/restore`, { commit_message: message });
}

export function deleteTemplateVersion(id: string, revision: number): Promise<{ deleted: boolean }> {
  return del(`${hubTemplatePath(id)}/versions/${revision}`);
}
