import { isDirectConversation } from "@/models/conversations";
import type { IMConversation } from "@/models/conversations";
import type { ResourceType } from "@/models/agentResources";

type ValueOf<T> = T[keyof T];

export const WorkspacePaneTypes = {
  drive: "drive",
  conversation: "conversation",
  agent: "agent",
  notifications: "notifications",
  human: "human",
  team: "team",
  computer: "computer",
  modelProvider: "model_provider",
  apps: "apps",
  hub: "hub",
  task: "task",
  settings: "settings",
} as const;

export type WorkspacePaneType = ValueOf<typeof WorkspacePaneTypes>;

export const WorkspaceTabs = {
  messages: "messages",
  threads: "threads",
  agents: "agents",
  hub: "hub",
  tasks: "tasks",
} as const;

export type WorkspaceTab = ValueOf<typeof WorkspaceTabs>;

export const WORKSPACE_TABS = [
  WorkspaceTabs.messages,
  WorkspaceTabs.threads,
  WorkspaceTabs.agents,
  WorkspaceTabs.hub,
  WorkspaceTabs.tasks,
] as const;

export const DefaultWorkspacePaneIds = {
  computer: "local",
  hub: "hub",
} as const;

export const WorkspaceRouteSegments = {
  drive: "drive",
  computer: "computer",
  agents: "agents",
  agent: "agent",
  notifications: "notifications",
  humans: "humans",
  human: "human",
  teams: "teams",
  team: "team",
  models: "models",
  model: "model",
  resources: "resources",
  hub: "hub",
  templates: "templates",
  skills: "skills",
  mcpServers: "mcp-servers",
  apps: "connectors",
  knowledgeBases: "knowledge-bases",
  tasks: "tasks",
  scheduledTasks: "scheduled-tasks",
  channels: "channels",
  channel: "channel",
  dms: "dms",
  dm: "dm",
  rooms: "rooms",
  room: "room",
  conversations: "conversations",
  conversation: "conversation",
  settings: "settings",
} as const;

const agentRouteSegments = new Set<string>([WorkspaceRouteSegments.agents, WorkspaceRouteSegments.agent]);
const humanRouteSegments = new Set<string>([WorkspaceRouteSegments.humans, WorkspaceRouteSegments.human]);
const teamRouteSegments = new Set<string>([WorkspaceRouteSegments.teams, WorkspaceRouteSegments.team]);
const modelRouteSegments = new Set<string>([WorkspaceRouteSegments.models, WorkspaceRouteSegments.model]);
const conversationRouteSegments = new Set<string>([
  WorkspaceRouteSegments.channels,
  WorkspaceRouteSegments.channel,
  WorkspaceRouteSegments.dms,
  WorkspaceRouteSegments.dm,
  WorkspaceRouteSegments.rooms,
  WorkspaceRouteSegments.room,
  WorkspaceRouteSegments.conversations,
  WorkspaceRouteSegments.conversation,
]);

export type WorkspacePane = {
  type: WorkspacePaneType;
  id?: string;
  taskBoardView?: "tasks" | "scheduled";
  resourceType?: "knowledge" | "mcp" | "skill" | "template";
};

export type CollapsedWorkspaceGroups = Record<string, boolean>;

export function agentTemplatesSearch(templateID: string, filter: "official" | "personal" | "mine" | "local"): string {
  return `?${new URLSearchParams({ tab: "templates", filter, template: templateID })}`;
}

export function agentPlazaSearch(): string {
  return "?tab=plaza";
}

export function cloudAgentSearch(id: string): string {
  return `?${new URLSearchParams({ cloud: id })}`;
}

export function pathForNewCloudTask(agentID: string): string {
  return `/new?${new URLSearchParams({ cloud: agentID })}`;
}

export function pathForNewAgentTask(agentID: string): string {
  return `/new?${new URLSearchParams({ agent: agentID })}`;
}

export function pathForNewTeamTask(teamID: string): string {
  return `/new?${new URLSearchParams({ team: teamID })}`;
}

export function paneFromLocation(pathname = window.location.pathname): WorkspacePane {
  const parts = String(pathname || "/")
    .split("/")
    .filter(Boolean)
    .map(decodePathSegment);
  const section = parts[0] || "";
  const id = parts[1] || "";

  if (section === WorkspaceRouteSegments.drive) return { type: WorkspacePaneTypes.drive, id: "" };
  if (section === WorkspaceRouteSegments.apps) return { type: WorkspacePaneTypes.apps, id };
  if (!section) {
    return { type: WorkspacePaneTypes.conversation, id: "" };
  }
  if (section === WorkspaceRouteSegments.computer) {
    return { type: WorkspacePaneTypes.computer, id: DefaultWorkspacePaneIds.computer };
  }
  if (agentRouteSegments.has(section)) {
    return { type: WorkspacePaneTypes.agent, id };
  }
  if (section === WorkspaceRouteSegments.notifications) {
    return { type: WorkspacePaneTypes.notifications, id: "" };
  }
  if (humanRouteSegments.has(section)) {
    return id
      ? { type: WorkspacePaneTypes.human, id }
      : { type: WorkspacePaneTypes.computer, id: DefaultWorkspacePaneIds.computer };
  }
  if (teamRouteSegments.has(section)) {
    if (id) {
      return { type: WorkspacePaneTypes.team, id };
    }
    return section === WorkspaceRouteSegments.teams
      ? { type: WorkspacePaneTypes.team, id: "" }
      : { type: WorkspacePaneTypes.computer, id: DefaultWorkspacePaneIds.computer };
  }
  if (modelRouteSegments.has(section)) {
    return id
      ? { type: WorkspacePaneTypes.modelProvider, id }
      : { type: WorkspacePaneTypes.computer, id: DefaultWorkspacePaneIds.computer };
  }
  if (section === WorkspaceRouteSegments.resources || section === WorkspaceRouteSegments.hub) {
    return { type: WorkspacePaneTypes.hub, id: DefaultWorkspacePaneIds.hub };
  }
  if (section === WorkspaceRouteSegments.templates) {
    return id
      ? { type: WorkspacePaneTypes.hub, id, resourceType: "template" }
      : { type: WorkspacePaneTypes.hub, id: DefaultWorkspacePaneIds.hub };
  }
  if (section === WorkspaceRouteSegments.skills) {
    return id
      ? { type: WorkspacePaneTypes.hub, id, resourceType: "skill" }
      : { type: WorkspacePaneTypes.hub, id: DefaultWorkspacePaneIds.hub };
  }
  if (section === WorkspaceRouteSegments.mcpServers) {
    return id
      ? { type: WorkspacePaneTypes.hub, id, resourceType: "mcp" }
      : { type: WorkspacePaneTypes.hub, id: DefaultWorkspacePaneIds.hub };
  }
  if (section === WorkspaceRouteSegments.knowledgeBases) {
    return { type: WorkspacePaneTypes.hub, id, resourceType: "knowledge" };
  }
  if (section === WorkspaceRouteSegments.scheduledTasks) {
    return { type: WorkspacePaneTypes.task, id: "", taskBoardView: "scheduled" };
  }
  if (section === WorkspaceRouteSegments.tasks) {
    return id ? { type: WorkspacePaneTypes.task, id } : { type: WorkspacePaneTypes.conversation, id: "" };
  }
  if (section === WorkspaceRouteSegments.settings) {
    return { type: WorkspacePaneTypes.settings, id: "" };
  }
  if (conversationRouteSegments.has(section)) {
    return id ? { type: WorkspacePaneTypes.conversation, id } : { type: WorkspacePaneTypes.conversation, id: "" };
  }
  return { type: WorkspacePaneTypes.conversation, id: "" };
}

export function pathForPane(
  pane: WorkspacePane | null | undefined,
  rooms: readonly Pick<IMConversation, "id" | "is_direct">[] = [],
): string {
  if (pane?.type === WorkspacePaneTypes.drive) return "/drive";
  if (pane?.type === WorkspacePaneTypes.apps)
    return pane.id ? `/connectors/${encodeURIComponent(pane.id)}` : "/connectors";
  if (!pane || pane.type === WorkspacePaneTypes.computer) {
    return `/${WorkspaceRouteSegments.computer}`;
  }
  if (pane.type === WorkspacePaneTypes.agent) {
    return pane.id ? `/${WorkspaceRouteSegments.agents}/${encodeURIComponent(pane.id)}` : "/agents";
  }
  if (pane.type === WorkspacePaneTypes.notifications) {
    return `/${WorkspaceRouteSegments.notifications}`;
  }
  if (pane.type === WorkspacePaneTypes.human && pane.id) {
    return `/${WorkspaceRouteSegments.humans}/${encodeURIComponent(pane.id)}`;
  }
  if (pane.type === WorkspacePaneTypes.team) {
    return pane.id
      ? `/${WorkspaceRouteSegments.teams}/${encodeURIComponent(pane.id)}`
      : `/${WorkspaceRouteSegments.teams}`;
  }
  if (pane.type === WorkspacePaneTypes.modelProvider && pane.id) {
    return `/${WorkspaceRouteSegments.models}/${encodeURIComponent(pane.id)}`;
  }
  if (pane.type === WorkspacePaneTypes.hub) {
    if (pane.resourceType === "template" && pane.id) {
      return `/${WorkspaceRouteSegments.templates}/${encodeURIComponent(pane.id)}`;
    }
    if (pane.resourceType === "skill" && pane.id) {
      return `/${WorkspaceRouteSegments.skills}/${encodeURIComponent(pane.id)}`;
    }
    if (pane.resourceType === "mcp") {
      return pane.id ? `/${WorkspaceRouteSegments.mcpServers}/${encodeURIComponent(pane.id)}` : "/connectors";
    }
    if (pane.resourceType === "knowledge") {
      return pane.id
        ? `/${WorkspaceRouteSegments.knowledgeBases}/${encodeURIComponent(pane.id)}`
        : `/${WorkspaceRouteSegments.knowledgeBases}`;
    }
    return `/${WorkspaceRouteSegments.resources}`;
  }
  if (pane.type === WorkspacePaneTypes.task) {
    if (pane.taskBoardView === "scheduled") {
      return `/${WorkspaceRouteSegments.scheduledTasks}`;
    }
    if (pane.id) {
      return `/${WorkspaceRouteSegments.tasks}/${encodeURIComponent(pane.id)}`;
    }
    return `/${WorkspaceRouteSegments.scheduledTasks}`;
  }
  if (pane.type === WorkspacePaneTypes.settings) {
    return `/${WorkspaceRouteSegments.settings}`;
  }
  if (pane.type === WorkspacePaneTypes.conversation && pane.id) {
    const room = rooms.find((item) => item.id === pane.id);
    const prefix =
      room && isDirectConversation(room) ? `/${WorkspaceRouteSegments.dms}/` : `/${WorkspaceRouteSegments.rooms}/`;
    return `${prefix}${encodeURIComponent(pane.id)}`;
  }
  return "/";
}

export function decodePathSegment(value: string): string {
  try {
    return decodeURIComponent(value || "");
  } catch (_) {
    return value || "";
  }
}

export function workspaceTabForPane(pane: WorkspacePane | null | undefined): WorkspaceTab {
  if (
    pane?.type === WorkspacePaneTypes.apps ||
    pane?.type === WorkspacePaneTypes.hub ||
    pane?.type === WorkspacePaneTypes.modelProvider
  ) {
    return WorkspaceTabs.hub;
  }
  if (pane?.type === WorkspacePaneTypes.task) {
    return WorkspaceTabs.tasks;
  }
  if (
    pane?.type === WorkspacePaneTypes.agent ||
    pane?.type === WorkspacePaneTypes.notifications ||
    pane?.type === WorkspacePaneTypes.human ||
    pane?.type === WorkspacePaneTypes.team ||
    pane?.type === WorkspacePaneTypes.computer
  ) {
    return WorkspaceTabs.agents;
  }
  return WorkspaceTabs.messages;
}

export function workspaceHasContextSidebar(pane: WorkspacePane | null | undefined): boolean {
  return (
    pane?.type !== WorkspacePaneTypes.drive &&
    pane?.type !== WorkspacePaneTypes.task &&
    pane?.type !== WorkspacePaneTypes.settings &&
    pane?.type !== WorkspacePaneTypes.hub &&
    pane?.type !== WorkspacePaneTypes.apps &&
    pane?.type !== WorkspacePaneTypes.modelProvider
  );
}

export function workspaceShowsFloatingChat(pane: WorkspacePane | null | undefined): boolean {
  return pane?.type !== WorkspacePaneTypes.conversation || !pane.id;
}

export function pathForAgentApps(agentID: string): string {
  return pathForAgentResources(agentID, "connector");
}

export function pathForAgentResources(agentID: string, resourceType: ResourceType): string {
  const tab = resourceType === "skill" ? "skills" : "connectors";
  return `${pathForPane({ type: WorkspacePaneTypes.agent, id: agentID })}?tab=${tab}`;
}
