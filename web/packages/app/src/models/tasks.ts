import { resolveAgentAvatarSource, type AgentLike, type AvatarLikeUser } from "@/models/agents";
import { localIdentitiesMatch } from "@/models/conversations";
import { normalizeAvatarPath } from "@/shared/avatar";

export type WorkspaceTask = {
  scion_branch?: string;
  scion_review?: number;
  scion_review_target?: string;
  scion_issue?: number;
  scion_path?: string;
  scion_commit?: string;
  scion_approved?: boolean;
  waiting_on_task_id?: string;
  recovery_required?: boolean;
  user_paused?: boolean;
  attempt?: number;
  review?: string;
  reviewed_by?: string;
  source_message_id?: string;
  goal_outcome?: string;
  report?: string;
  report_status?: string;
  id: string;
  assignment_type: string;
  assignment_id: string;
  team_id: string;
  team_title: string;
  execution_channel: string;
  room_id: string;
  room_title: string;
  parent_id: string;
  title: string;
  body: string;
  status: string;
  created_by: string;
  created_by_agent_name: string;
  assigned_to: string;
  assigned_to_agent_name: string;
  claimed_by: string;
  claimed_by_agent_name: string;
  priority: number;
  depends_on: string[];
  plan_summary: string;
  dispatched_at: string;
  result: string;
  error: string;
  created_at: string;
  updated_at: string;
};

export type WorkspaceTeamEvent = {
  seq: number;
  team_id: string;
  channel: string;
  room_id: string;
  type: string;
  actor_id: string;
  actor_agent_name: string;
  task_id: string;
  target_id: string;
  target_agent_name: string;
  summary: string;
  created_at: string;
};

export type WorkspaceTeam = {
  collaboration_guide?: string;
  id: string;
  title: string;
  description?: string;
  lead_agent_id: string;
  member_agent_ids: string[];
  status: string;
  created_at: string;
  updated_at: string;
  skipped_resources_by_member?: Array<{
    member_id: string;
    member_name: string;
    resources: Array<{ type: string; name: string }>;
  }>;
};

export type WorkspaceTaskGroup = {
  task: WorkspaceTask;
  children: WorkspaceTask[];
};

export type WorkspaceTaskColumn = {
  status: string;
  tasks: WorkspaceTask[];
};

export const TASK_BOARD_STATUSES = ["pending", "assigned", "in_progress", "blocked", "completed", "failed"] as const;

export function normalizeTaskList(input: unknown): WorkspaceTask[] {
  if (!Array.isArray(input)) {
    return [];
  }
  return input
    .map(normalizeTask)
    .filter((item): item is WorkspaceTask => Boolean(item))
    .sort(compareTasks);
}

export function normalizeTeamList(input: unknown): WorkspaceTeam[] {
  if (!Array.isArray(input)) {
    return [];
  }
  return input
    .map(normalizeTeam)
    .filter((item): item is WorkspaceTeam => Boolean(item))
    .sort((left, right) => displayTeam(left).localeCompare(displayTeam(right)) || left.id.localeCompare(right.id));
}

export function normalizeTeamEventList(input: unknown): WorkspaceTeamEvent[] {
  if (!Array.isArray(input)) {
    return [];
  }
  return input
    .map(normalizeTeamEvent)
    .filter((item): item is WorkspaceTeamEvent => Boolean(item))
    .sort((left, right) => left.seq - right.seq || left.created_at.localeCompare(right.created_at));
}

export function normalizeTeam(input: unknown): WorkspaceTeam | null {
  if (!input || typeof input !== "object") {
    return null;
  }
  const item = input as Record<string, unknown>;
  const id = text(item.id);
  if (!id) {
    return null;
  }
  return {
    id,
    title: text(item.title),
    description: text(item.description),
    collaboration_guide: text(item.collaboration_guide),
    lead_agent_id: text(item.lead_agent_id),
    member_agent_ids: stringArray(item.member_agent_ids),
    status: text(item.status) || "active",
    created_at: text(item.created_at),
    updated_at: text(item.updated_at),
    skipped_resources_by_member: Array.isArray(item.skipped_resources_by_member)
      ? item.skipped_resources_by_member
          .map((rawMember) => {
            if (!rawMember || typeof rawMember !== "object") return null;
            const member = rawMember as Record<string, unknown>;
            return {
              member_id: text(member.member_id),
              member_name: text(member.member_name),
              resources: Array.isArray(member.resources)
                ? member.resources
                    .map((rawResource) => {
                      if (!rawResource || typeof rawResource !== "object") return null;
                      const resource = rawResource as Record<string, unknown>;
                      return { type: text(resource.type), name: text(resource.name) };
                    })
                    .filter((resource): resource is { type: string; name: string } => Boolean(resource))
                : [],
            };
          })
          .filter((member): member is NonNullable<typeof member> => Boolean(member))
      : undefined,
  };
}

export function normalizeTeamEvent(input: unknown): WorkspaceTeamEvent | null {
  if (!input || typeof input !== "object") {
    return null;
  }
  const item = input as Record<string, unknown>;
  const type = text(item.type);
  const teamID = text(item.team_id);
  if (!type || !teamID) {
    return null;
  }
  return {
    seq: numberValue(item.seq),
    team_id: teamID,
    channel: text(item.channel) || "csgclaw",
    room_id: text(item.room_id),
    type,
    actor_id: text(item.actor_id),
    actor_agent_name: text(item.actor_agent_name),
    task_id: text(item.task_id),
    target_id: text(item.target_id),
    target_agent_name: text(item.target_agent_name),
    summary: text(item.summary),
    created_at: text(item.created_at),
  };
}

export function normalizeTask(input: unknown): WorkspaceTask | null {
  if (!input || typeof input !== "object") {
    return null;
  }
  const item = input as Record<string, unknown>;
  const id = text(item.id);
  const teamID = text(item.team_id);
  const assignmentType = text(item.assignment_type) || (teamID ? "team" : "");
  const assignmentID = text(item.assignment_id) || teamID;
  const roomID = text(item.room_id);
  if (!id || !assignmentType || !assignmentID) {
    return null;
  }
  return {
    id,
    ...(assignmentType === "room"
      ? {
          ...(item.scion_path
            ? {
                scion_path: text(item.scion_path),
                scion_issue: numberValue(item.scion_issue),
                scion_branch: text(item.scion_branch),
                scion_review: numberValue(item.scion_review),
                scion_review_target: text(item.scion_review_target),
                scion_commit: text(item.scion_commit),
                scion_approved: item.scion_approved === true,
              }
            : {}),
          goal_outcome: text(item.goal_outcome),
          report: text(item.report),
          report_status: text(item.report_status),
          attempt: numberValue(item.attempt),
          waiting_on_task_id: text(item.waiting_on_task_id),
          recovery_required: item.recovery_required === true,
          user_paused: item.user_paused === true,
          review: text(item.review),
          reviewed_by: text(item.reviewed_by),
          source_message_id: text(item.source_message_id),
        }
      : {}),
    assignment_type: assignmentType,
    assignment_id: assignmentID,
    team_id: teamID || (assignmentType === "team" ? assignmentID : ""),
    team_title: text(item.team_title),
    execution_channel: text(item.execution_channel) || "csgclaw",
    room_id: roomID,
    room_title: text(item.room_title),
    parent_id: text(item.parent_id),
    title: text(item.title) || id,
    body: text(item.body),
    status: text(item.status) || "pending",
    created_by: text(item.created_by),
    created_by_agent_name: text(item.created_by_agent_name),
    assigned_to: text(item.assigned_to),
    assigned_to_agent_name: text(item.assigned_to_agent_name),
    claimed_by: text(item.claimed_by),
    claimed_by_agent_name: text(item.claimed_by_agent_name),
    priority: numberValue(item.priority),
    depends_on: stringArray(item.depends_on),
    plan_summary: text(item.plan_summary),
    dispatched_at: text(item.dispatched_at),
    result: text(item.result),
    error: text(item.error),
    created_at: text(item.created_at),
    updated_at: text(item.updated_at),
  };
}

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

/** Locale-neutral absolute timestamp for task/team detail surfaces. */
export function formatTaskUpdatedAt(value: string, _locale?: string): string {
  const date = value ? new Date(value) : null;
  if (!date || Number.isNaN(date.getTime())) {
    return "-";
  }
  const year = date.getFullYear();
  const month = pad2(date.getMonth() + 1);
  const day = pad2(date.getDate());
  const hours = pad2(date.getHours());
  const minutes = pad2(date.getMinutes());
  return `${year}.${month}.${day} ${hours}:${minutes}`;
}

export function formatTaskUpdatedRelative(value: string, locale?: string, now = new Date()): string {
  const date = value ? new Date(value) : null;
  if (!date || Number.isNaN(date.getTime()) || Number.isNaN(now.getTime())) {
    return "-";
  }

  const diffMs = date.getTime() - now.getTime();
  const absMs = Math.abs(diffMs);
  const second = 1000;
  const minute = 60 * second;
  const hour = 60 * minute;
  const day = 24 * hour;
  const month = 30 * day;
  const year = 365 * day;

  let amount: number;
  let unit: Intl.RelativeTimeFormatUnit;
  if (absMs < minute) {
    amount = Math.round(diffMs / second);
    unit = "second";
  } else if (absMs < hour) {
    amount = Math.round(diffMs / minute);
    unit = "minute";
  } else if (absMs < day) {
    amount = Math.round(diffMs / hour);
    unit = "hour";
  } else if (absMs < month) {
    amount = Math.round(diffMs / day);
    unit = "day";
  } else if (absMs < year) {
    amount = Math.round(diffMs / month);
    unit = "month";
  } else {
    amount = Math.round(diffMs / year);
    unit = "year";
  }

  return new Intl.RelativeTimeFormat(locale || undefined, { numeric: "auto" }).format(amount, unit);
}

export function displayTaskTeam(task: WorkspaceTask): string {
  if (task.assignment_type === "room") return task.room_title || task.room_id;
  if (task.assignment_type === "agent") {
    return task.assigned_to_agent_name || task.assigned_to || task.assignment_id;
  }
  return task.team_title || task.team_id;
}

export function displayTaskRoom(task: WorkspaceTask): string {
  return task.room_title || task.room_id;
}

export function displayTaskAssignedAgent(task: WorkspaceTask): string {
  return task.assigned_to_agent_name;
}

export function displayTaskClaimedAgent(task: WorkspaceTask): string {
  return task.claimed_by_agent_name;
}

export function displayTaskWorker(task: WorkspaceTask): string {
  return displayTaskClaimedAgent(task) || displayTaskAssignedAgent(task);
}

export function displayTaskAssignmentTarget(task: WorkspaceTask): string {
  if (task.assignment_type === "room") return displayTaskAssignedAgent(task);
  if (task.parent_id) {
    return displayTaskAssignedAgent(task);
  }
  if (task.assignment_type === "agent") {
    return displayTaskAssignedAgent(task);
  }
  return task.team_title;
}

export function displayTaskRoomTitle(task: WorkspaceTask): string {
  return task.room_title;
}

export function taskExecutionRoomID(
  task: WorkspaceTask,
  children: readonly WorkspaceTask[],
  _teams: readonly WorkspaceTeam[] = [],
): string {
  if (task.room_id) {
    return task.room_id;
  }
  const child = children.find((item) => item.room_id);
  return child?.room_id || task.room_id;
}

export function taskUsesExecutionRoom(
  task: WorkspaceTask,
  teams: readonly WorkspaceTeam[] = [],
  children: readonly WorkspaceTask[] = [],
): boolean {
  const roomID = taskExecutionRoomID(task, children, teams);
  return Boolean(roomID);
}

export function displayTeam(team: WorkspaceTeam): string {
  return team.title || team.id;
}

export function teamMemberIDs(team: WorkspaceTeam): string[] {
  const ids = new Set(team.member_agent_ids ?? []);
  if (team.lead_agent_id) {
    const altID = team.lead_agent_id.startsWith("u-") ? team.lead_agent_id.slice(2) : "u-" + team.lead_agent_id;
    ids.delete(altID);
    ids.add(team.lead_agent_id);
  }
  return Array.from(ids);
}

export function resolveTeamAvatarMembers(
  team: WorkspaceTeam,
  agents: readonly AgentLike[],
  usersById?: Map<string, AvatarLikeUser> | null,
) {
  const members = teamMemberIDs(team).map((memberID) => {
    const agent = agents.find((item) => localIdentitiesMatch(item.id, memberID));
    const avatar = resolveAgentAvatarSource(agent, usersById) || agent?.avatar || "";
    return {
      id: memberID,
      name: agent?.name || memberID,
      avatar,
      accent_hex: undefined,
    };
  });
  const membersWithAvatar = members
    .filter((member) => Boolean(normalizeAvatarPath(member.avatar)))
    .sort(
      (left, right) =>
        Number(localIdentitiesMatch(right.id, team.lead_agent_id)) -
        Number(localIdentitiesMatch(left.id, team.lead_agent_id)),
    );
  return membersWithAvatar.length ? membersWithAvatar : members;
}

type TranslateFn = (key: string) => string;

export function taskStatusLabel(status: unknown, t: TranslateFn): string {
  const normalized = String(status || "pending").trim();
  const key = `taskStatus.${normalized}`;
  const label = t(key);
  return label === key ? normalized : label;
}

export function taskStatusShortLabel(status: unknown, t: TranslateFn): string {
  const normalized = String(status || "pending").trim();
  const key = `taskStatusShort.${normalized}`;
  const label = t(key);
  return label === key ? taskStatusLabel(normalized, t) : label;
}

export function normalizeTaskStatus(status: unknown): string {
  const normalized = String(status || "pending").trim();
  return normalized || "pending";
}

export function teamStatusLabel(status: unknown, t: TranslateFn): string {
  const normalized = String(status || "active")
    .trim()
    .toLowerCase();
  if (normalized === "active") {
    return t("teamStatusActive");
  }
  if (normalized === "paused") {
    return t("teamStatusPaused");
  }
  if (normalized === "archived") {
    return t("teamStatusArchived");
  }
  return normalized || t("teamStatusActive");
}

export function rootTasks(tasks: readonly WorkspaceTask[]): WorkspaceTask[] {
  return tasks.filter((task) => !task.parent_id);
}

export function taskChildren(tasks: readonly WorkspaceTask[], parentID: string): WorkspaceTask[] {
  return tasks.filter((task) => task.parent_id === parentID).sort(compareTasks);
}

export type TaskSidebarPhase = "idle" | "planning" | "dispatching";

type ResolveTaskSidebarPhaseOptions = {
  planningTaskID?: string;
  startingTaskID?: string;
};

export function resolveTaskSidebarPhase(
  task: WorkspaceTask,
  children: readonly WorkspaceTask[],
  options: ResolveTaskSidebarPhaseOptions = {},
): TaskSidebarPhase {
  if (options.planningTaskID === task.id) {
    return "planning";
  }
  if (options.startingTaskID === task.id) {
    return "dispatching";
  }

  const status = normalizeTaskStatus(task.status);
  if (status === "failed" || status === "cancelled" || status === "completed") {
    return "idle";
  }

  if (children.length === 0) {
    if (task.assignment_type === "agent") {
      return "idle";
    }
    if ((status === "pending" || status === "assigned") && !task.plan_summary.trim()) {
      return "planning";
    }
    return "idle";
  }

  return "idle";
}

export function shouldPollTransitionalTasks(tasks: readonly WorkspaceTask[]): boolean {
  return rootTasks(tasks).some((task) => {
    const children = taskChildren(tasks, task.id);
    return resolveTaskSidebarPhase(task, children) === "planning";
  });
}

export function groupTasksByParent(tasks: readonly WorkspaceTask[]): WorkspaceTaskGroup[] {
  const byID = new Map(tasks.map((task) => [task.id, task]));
  const childrenByParent = new Map<string, WorkspaceTask[]>();
  const roots: WorkspaceTask[] = [];

  for (const task of tasks) {
    if (!task.parent_id || !byID.has(task.parent_id)) {
      roots.push(task);
      continue;
    }
    const children = childrenByParent.get(task.parent_id) ?? [];
    children.push(task);
    childrenByParent.set(task.parent_id, children);
  }

  return roots.map((task) => ({
    task,
    children: (childrenByParent.get(task.id) ?? []).slice().sort(compareTasks),
  }));
}

export function boardColumnsForTask(tasks: readonly WorkspaceTask[], parentID: string): WorkspaceTaskColumn[] {
  return boardColumnsForTasks(taskChildren(tasks, parentID));
}

export function boardColumnsForTasks(tasks: readonly WorkspaceTask[]): WorkspaceTaskColumn[] {
  const defaultStatuses: readonly string[] = TASK_BOARD_STATUSES;
  const extraStatuses = Array.from(
    new Set(tasks.map((task) => task.status).filter((status) => !defaultStatuses.includes(status))),
  ).sort();
  return [...TASK_BOARD_STATUSES, ...extraStatuses].map((status) => ({
    status,
    tasks: tasks.filter((task) => task.status === status),
  }));
}

export function rootTaskForTask(
  tasks: readonly WorkspaceTask[],
  task: WorkspaceTask | null | undefined,
): WorkspaceTask | null {
  if (!task) {
    return null;
  }
  if (!task.parent_id) {
    return task;
  }
  return tasks.find((item) => item.id === task.parent_id) ?? task;
}

function compareTasks(left: WorkspaceTask, right: WorkspaceTask): number {
  const leftTime = Date.parse(left.updated_at || "");
  const rightTime = Date.parse(right.updated_at || "");
  if (Number.isFinite(leftTime) && Number.isFinite(rightTime) && leftTime !== rightTime) {
    return rightTime - leftTime;
  }
  if (left.priority !== right.priority) {
    return right.priority - left.priority;
  }
  if (left.team_id !== right.team_id) {
    return left.team_id.localeCompare(right.team_id);
  }
  if (left.assignment_id !== right.assignment_id) {
    return left.assignment_id.localeCompare(right.assignment_id);
  }
  return left.id.localeCompare(right.id);
}

function text(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function stringArray(value: unknown): string[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.map((item) => text(item)).filter(Boolean);
}

function numberValue(value: unknown): number {
  const parsed = typeof value === "number" ? value : Number(value);
  return Number.isFinite(parsed) ? parsed : 0;
}
