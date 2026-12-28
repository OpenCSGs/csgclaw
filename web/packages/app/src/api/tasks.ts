import type { RoomTaskEvent } from "@/models/roomTasks";
import { del, get, patch, post } from "@/api/client";
import {
  normalizeTask,
  normalizeTaskList,
  normalizeTeam,
  normalizeTeamEventList,
  normalizeTeamList,
} from "@/models/tasks";
import type { WorkspaceTask, WorkspaceTeam, WorkspaceTeamEvent } from "@/models/tasks";

export type CreateTeamPayload = {
  template_id?: string;
  expected_template_uid?: string;
  expected_revision?: number;
  expected_updated_at?: string;
  request_id?: string;
  description?: string;
  collaboration_guide?: string;
  lead_agent_id?: string;
  member_agent_ids?: string[];
  title?: string;
};

export type UpdateTeamPayload = {
  description?: string;
  collaboration_guide?: string;
  lead_agent_id?: string;
  member_agent_ids?: string[];
  status?: string;
  title?: string;
};

export type CreateWorkspaceTaskPayload = {
  agent_id?: string;
  assign_to?: string;
  assignment_id?: string;
  assignment_type?: "team" | "agent";
  body?: string;
  created_by?: string;
  execution_channel?: string;
  priority?: number;
  team_id?: string;
  title: string;
};

export async function fetchGlobalTasks(): Promise<WorkspaceTask[]> {
  return normalizeTaskList(await get<unknown>("/api/v1/tasks"));
}

export async function fetchRoomTasks(roomID: string, signal?: AbortSignal): Promise<WorkspaceTask[]> {
  return normalizeTaskList(
    await get<unknown>(`/api/v1/rooms/${encodeURIComponent(roomID)}/tasks`, { signal, cache: "no-store" }),
  );
}

export async function fetchTeams(): Promise<WorkspaceTeam[]> {
  return normalizeTeamList(await get<unknown>("/api/v1/teams"));
}

export async function fetchTeamEvents(teamID: string): Promise<WorkspaceTeamEvent[]> {
  const normalizedTeamID = String(teamID || "").trim();
  if (!normalizedTeamID) {
    return [];
  }
  return normalizeTeamEventList(await get<unknown>(`/api/v1/teams/${encodeURIComponent(normalizedTeamID)}/events`));
}

export type PlanWorkspaceTaskPayload = {
  team_id: string;
  task_id: string;
  actor_id?: string;
  auto_start?: boolean;
};

export type PlanWorkspaceTaskResponse = {
  task: WorkspaceTask;
  created_tasks: WorkspaceTask[];
  already_planned: boolean;
  planning: boolean;
  started: boolean;
  scheduled_tasks: number;
};

export type StartWorkspaceTaskPayload = {
  team_id: string;
  task_id: string;
  actor_id?: string;
};

export type StartWorkspaceTaskResponse = {
  task: WorkspaceTask;
  scheduled_tasks: number;
};

export async function createTeamRequest(payload: CreateTeamPayload): Promise<WorkspaceTeam> {
  const request: Record<string, unknown> = {
    title: payload.title,
  };
  if (payload.request_id) request.request_id = payload.request_id;
  if (payload.template_id) {
    request.template_id = payload.template_id;
    request.expected_template_uid = payload.expected_template_uid;
    request.expected_revision = payload.expected_revision;
    request.expected_updated_at = payload.expected_updated_at;
  }
  if (payload.collaboration_guide !== undefined) request.collaboration_guide = payload.collaboration_guide;
  if (payload.description !== undefined) {
    request.description = payload.description;
  }
  if (payload.lead_agent_id !== undefined) {
    request.lead_agent_id = payload.lead_agent_id;
  }
  if (payload.member_agent_ids !== undefined) {
    request.member_agent_ids = payload.member_agent_ids;
  }

  const team = normalizeTeam(await post<unknown>("/api/v1/teams", request));
  if (!team) {
    throw new Error("Invalid team response");
  }
  return team;
}

export async function updateTeamRequest(teamID: string, payload: UpdateTeamPayload): Promise<WorkspaceTeam> {
  const normalizedTeamID = String(teamID || "").trim();
  if (!normalizedTeamID) {
    throw new Error("Team ID is required");
  }
  const request: Record<string, unknown> = {};
  if (payload.collaboration_guide !== undefined) request.collaboration_guide = payload.collaboration_guide;
  if (payload.description !== undefined) {
    request.description = payload.description;
  }
  if (payload.title !== undefined) {
    request.title = payload.title;
  }
  if (payload.lead_agent_id !== undefined) {
    request.lead_agent_id = payload.lead_agent_id;
  }
  if (payload.member_agent_ids !== undefined) {
    request.member_agent_ids = payload.member_agent_ids;
  }
  if (payload.status !== undefined) {
    request.status = payload.status;
  }

  const team = normalizeTeam(await patch<unknown>(`/api/v1/teams/${encodeURIComponent(normalizedTeamID)}`, request));
  if (!team) {
    throw new Error("Invalid team response");
  }
  return team;
}

export async function deleteTeamRequest(teamID: string): Promise<void> {
  const normalizedTeamID = String(teamID || "").trim();
  if (!normalizedTeamID) {
    throw new Error("Team ID is required");
  }
  await del<void>(`/api/v1/teams/${encodeURIComponent(normalizedTeamID)}`);
}

export async function createWorkspaceTask(payload: CreateWorkspaceTaskPayload): Promise<WorkspaceTask> {
  const assignmentType = payload.assignment_type || (payload.agent_id ? "agent" : "team");
  if (assignmentType === "agent") {
    const agentID = String(payload.agent_id || payload.assignment_id || "").trim();
    if (!agentID) {
      throw new Error("Agent ID is required");
    }
    const task = normalizeTask(
      await post<unknown>("/api/v1/agent-tasks", {
        agent_id: agentID,
        body: payload.body || undefined,
        created_by: payload.created_by || undefined,
        title: payload.title,
      }),
    );
    if (!task) {
      throw new Error("Invalid task response");
    }
    return task;
  }

  const teamID = String(payload.team_id || payload.assignment_id || "").trim();
  if (!teamID) {
    throw new Error("Team ID is required");
  }
  const response = await post<unknown>(`/api/v1/teams/${encodeURIComponent(teamID)}/tasks/batch`, {
    created_by: payload.created_by || undefined,
    execution_channel: payload.execution_channel || "csgclaw",
    tasks: [
      {
        assign_to: payload.assign_to || undefined,
        body: payload.body || undefined,
        priority: payload.priority || undefined,
        title: payload.title,
      },
    ],
  });
  const task = normalizeCreatedTask(response);
  if (!task) {
    throw new Error("Invalid task response");
  }
  return task;
}

export async function planWorkspaceTask(payload: PlanWorkspaceTaskPayload): Promise<PlanWorkspaceTaskResponse> {
  const response = await post<unknown>(
    `/api/v1/teams/${encodeURIComponent(payload.team_id)}/tasks/${encodeURIComponent(payload.task_id)}/plan`,
    {
      actor_id: payload.actor_id || undefined,
      auto_start: Boolean(payload.auto_start),
    },
  );
  const parsed = response as Record<string, unknown>;
  const task = normalizeTask(parsed.task);
  if (!task) {
    throw new Error("Invalid plan task response");
  }
  return {
    task,
    created_tasks: normalizeTaskList(parsed.created_tasks),
    already_planned: typeof parsed.already_planned === "boolean" ? parsed.already_planned : false,
    planning: typeof parsed.planning === "boolean" ? parsed.planning : false,
    started: typeof parsed.started === "boolean" ? parsed.started : false,
    scheduled_tasks: numberValue(parsed.scheduled_tasks),
  };
}

export async function startWorkspaceTask(payload: StartWorkspaceTaskPayload): Promise<StartWorkspaceTaskResponse> {
  const response = await post<unknown>(
    `/api/v1/teams/${encodeURIComponent(payload.team_id)}/tasks/${encodeURIComponent(payload.task_id)}/start`,
    {
      actor_id: payload.actor_id || undefined,
    },
  );
  const parsed = response as Record<string, unknown>;
  const task = normalizeTask(parsed.task);
  if (!task) {
    throw new Error("Invalid start task response");
  }
  return {
    task,
    scheduled_tasks: numberValue(parsed.scheduled_tasks),
  };
}

function normalizeCreatedTask(input: unknown): WorkspaceTask | null {
  if (!input || typeof input !== "object") {
    return null;
  }
  const item = input as Record<string, unknown>;
  if (Array.isArray(item.tasks)) {
    return normalizeTask(item.tasks[0]);
  }
  return normalizeTask(input);
}

function numberValue(value: unknown): number {
  const parsed = typeof value === "number" ? value : Number(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

export async function fetchRoomTaskEvents(
  roomID: string,
  taskID: string,
  signal?: AbortSignal,
): Promise<RoomTaskEvent[]> {
  return get<RoomTaskEvent[]>(
    `/api/v1/rooms/${encodeURIComponent(roomID)}/tasks/${encodeURIComponent(taskID)}/events`,
    { signal },
  );
}
export async function stopRoomTask(roomID: string, taskID: string): Promise<void> {
  await post(`/api/v1/rooms/${encodeURIComponent(roomID)}/tasks/${encodeURIComponent(taskID)}/stop`, {});
}
