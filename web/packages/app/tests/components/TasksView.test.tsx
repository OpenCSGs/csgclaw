import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { SetStateAction } from "react";
import { vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { TasksView } from "@/pages/TasksPage/components";
import { CalendarMonth } from "@/pages/TasksPage/components/TasksView/ScheduleControls/CalendarMonth";
import { ScheduledTaskFormFields } from "@/pages/TasksPage/components/TasksView/ScheduledTaskFormFields";
import { TaskCreateDialog } from "@/pages/TasksPage/components/TasksView/TaskCreateDialog";
import type { ScheduledTaskFormDraft, TaskCreateDraft } from "@/pages/TasksPage/components/TasksView/taskDialogTypes";
import type { AgentLike } from "@/models/agents";
import type { TranslateFn } from "@/models/conversations";
import type { WorkspaceScheduledTask, WorkspaceScheduledTaskRun } from "@/models/scheduledTasks";
import type { WorkspaceTask, WorkspaceTeam, WorkspaceTeamEvent } from "@/models/tasks";

async function selectScheduleTime(trigger: string, hour: number, minute: number) {
  fireEvent.click(screen.getByRole("button", { name: trigger }));
  for (const [label, number] of [
    ["scheduledTaskHourColumn", hour],
    ["scheduledTaskMinuteColumn", minute],
  ] as const) {
    const list = await screen.findByRole("listbox", { name: createTranslator("en")(label) });
    fireEvent.click(within(list).getByRole("option", { name: String(number).padStart(2, "0") }));
  }
  fireEvent.click(screen.getByRole("button", { name: createTranslator("en")("confirm") }));
}

const labels: Record<string, string> = {
  mainTaskBoardTitle: "Task board",
  mainTaskBoardSubtitle: "Browse tasks",
  subTaskBoardTitle: "Sub-task board",
  taskAssigneeLabel: "Assignee",
  taskAssigneeUnassigned: "Unassigned",
  taskBoardColumnEmpty: "No tasks",
  taskBoardNoChildren: "No child tasks",
  taskCardUpdatedAt: "Updated {time}",
  taskChildrenCount: "{count} child tasks",
  taskChildrenLabel: "Child tasks",
  taskClaimedByLabel: "Claimed by",
  taskDependencyGraphLabel: "Dependency flow",
  taskDependsOnLabel: "Depends on",
  taskDescriptionLabel: "Description",
  taskDescriptionPlaceholder: "Optional: add background, target outcome, scope, and acceptance notes",
  taskExecutionChannelLabel: "Channel type",
  taskMetadataLabel: "Task info",
  taskNoDependencies: "No dependencies",
  taskOpenExecutionRoom: "Open execution room",
  taskOpenExecutionRoomShort: "Room",
  taskOpenConversation: "View history",
  scheduledTaskRunDetails: "View details",
  scheduledTaskViewConversation: "View conversation",
  taskConversationUnavailable: "Cannot open history. The execution conversation was deleted or is unavailable.",
  taskResultLabel: "Result",
  taskParentDetailTitle: "Task detail",
  taskRoomLabel: "Room",
  taskCreate: "New task",
  taskCreateSubmit: "Create",
  taskCreateSubtitle: "Create a task",
  taskCreateTitle: "New task",
  taskTimelineChildTask: "Child task",
  taskTimelineCollapse: "Collapse",
  taskTimelineCollapsedSummary: "{count} events collapsed",
  taskTimelineCreated: "Task created",
  taskTimelineCompleted: "Task completed",
  taskTimelineDispatched: "Task dispatched",
  taskTimelineAssigned: "Task assigned",
  taskTimelineClaimed: "Task claimed",
  taskTimelineEventsCount: "{count} events",
  taskTimelineExpand: "Expand",
  taskTimelineMainTask: "Task",
  taskTimelinePlanned: "Task planned",
  taskActivityEmpty: "No activity",
  taskActivityLabel: "Activity",
  taskActivityTargetLabel: "Target",
  taskActiveWorkerPlanning: "planning",
  taskActiveWorkerWorking: "working",
  taskActiveWorkerDone: "done",
  tasksActionsLabel: "Task actions",
  tasksDetailPlaceholder: "No description",
  tasksDetailLabel: "Task detail",
  tasksRefresh: "Refresh tasks",
  tasksRefreshShort: "Refresh",
  taskTitleLabel: "Title",
  taskTitlePlaceholder: "Required: add a task title",
  taskTitleRequired: "Title is required.",
  taskStatus: "Status",
  taskAssignmentLabel: "Assign to",
  taskAssignmentTeamGroup: "Teams",
  taskAssignmentAgentGroup: "Agents",
  taskAssignmentPlaceholder: "Choose an assignee",
  taskAssignmentRequired: "Choose an assignee.",
  taskTeamLabel: "Team",
  scheduledTasksTab: "Scheduled",
  scheduledTasksEmpty: "No scheduled tasks yet.",
  scheduledTaskCreate: "New scheduled task",
  scheduledTaskCreateSubmit: "Save",
  scheduledTaskCreateTitle: "New scheduled task",
  scheduledTaskCreateSubtitle: "Create scheduled task",
  scheduledTaskEdit: "Edit",
  scheduledTaskDelete: "Delete",
  scheduledTaskDeleteConfirmMessage: 'Delete scheduled task "{title}"? This action cannot be undone.',
  scheduledTaskEditTitle: "Edit scheduled task",
  scheduledTaskEditSubtitle: "Edit scheduled task",
  scheduledTaskSaveChanges: "Save changes",
  scheduledTaskAgentLabel: "Assign to",
  scheduledTaskAgentPlaceholder: "Choose an agent",
  scheduledTaskAgentRequired: "Choose an agent.",
  scheduledTaskPromptLabel: "Prompt",
  scheduledTaskPromptPlaceholder: "Prompt sent to the agent",
  scheduledTaskPromptRequired: "Prompt is required.",
  scheduledTaskRecurrenceLabel: "Schedule",
  scheduledTaskRecurrenceOnce: "Does not repeat",
  scheduledTaskRecurrenceDaily: "Daily",
  scheduledTaskRecurrenceWeekly: "Weekly",
  scheduledTaskRecurrenceMonthly: "Monthly",
  scheduledTaskDateLabel: "Date",
  scheduledTaskDateRequired: "Choose a date.",
  scheduledTaskTimeLabel: "Time",
  scheduledTaskTimeRequired: "Choose a time.",
  scheduledTaskExpiresLabel: "End date (optional)",
  scheduledTaskNextRunLabel: "Next run",
  scheduledTaskLastRunLabel: "Last run",
  scheduledTaskLatestResult: "Latest run result",
  scheduledTaskRunsTitle: "Run history",
  scheduledTaskRunsEmpty: "No runs yet.",
  scheduledTaskRunNow: "Run now",
  scheduledTaskEnable: "Enable",
  scheduledTaskDisable: "Disable",
  scheduledTaskCompleted: "Completed",
  scheduledTaskActiveTask: "Task running",
  scheduledTaskStatusEnabled: "Enabled",
  scheduledTaskStatusDisabled: "Disabled",
  scheduledTaskStatusRunning: "Running",
  scheduledTaskRunTriggeredStatus: "Triggered",
  scheduledTaskRunFailedStatus: "Failed",
  scheduledTaskRunAgentMissingError:
    "The assigned agent was deleted or no longer exists. Choose another agent before running again.",
  generatedTaskDetailTitle: "Generated task detail",
  generatedTaskDetailEmpty: "Select a run record to inspect the generated task.",
  cancel: "Cancel",
  close: "Close",
};

const t: TranslateFn = (key, params = {}) => {
  if (key === "taskChildrenProgressAria") {
    return `${params.completed}/${params.total} child tasks completed`;
  }
  if (key === "taskChildrenCount") {
    return `${params.count} child tasks`;
  }
  if (key === "taskTimelineEventsCount") {
    return `${params.count} events`;
  }
  if (key === "taskTimelineCollapsedSummary") {
    return `${params.count} events collapsed`;
  }
  if (key === "taskCardUpdatedAt") {
    return `Updated ${params.time}`;
  }
  if (key === "scheduledTaskDeleteConfirmMessage") {
    return `Delete scheduled task "${params.title}"? This action cannot be undone.`;
  }
  if (key.startsWith("taskStatus.")) {
    return key.replace("taskStatus.", "");
  }
  return labels[key] ?? createTranslator("en")(key, params);
};

function applyStateAction<Value>(action: SetStateAction<Value>, current: Value): Value {
  return typeof action === "function" ? (action as (value: Value) => Value)(current) : action;
}

function task(overrides: Partial<WorkspaceTask>): WorkspaceTask {
  return {
    id: "task-1",
    assignment_type: "team",
    assignment_id: "team-1",
    team_id: "team-1",
    team_title: "te-team",
    execution_channel: "csgclaw",
    room_id: "room-1",
    room_title: "Room 1",
    parent_id: "",
    title: "Build blog",
    body: "Create the blog site",
    status: "pending",
    created_by: "manager",
    created_by_agent_name: "manager",
    assigned_to: "",
    assigned_to_agent_name: "",
    claimed_by: "",
    claimed_by_agent_name: "",
    priority: 0,
    depends_on: [],
    plan_summary: "",
    dispatched_at: "",
    result: "",
    error: "",
    created_at: "2026-06-01T00:00:00Z",
    updated_at: "2026-06-01T00:00:00Z",
    ...overrides,
  };
}

function team(overrides: Partial<WorkspaceTeam> = {}): WorkspaceTeam {
  return {
    id: "team-1",
    title: "dev-team",
    lead_agent_id: "",
    member_agent_ids: [],
    status: "active",
    created_at: "2026-06-01T00:00:00Z",
    updated_at: "2026-06-01T00:00:00Z",
    ...overrides,
  };
}

function agent(overrides: Partial<AgentLike> = {}): AgentLike {
  return {
    id: "agent-1",
    name: "Worker One",
    role: "worker",
    ...overrides,
  };
}

function scheduledTask(overrides: Partial<WorkspaceScheduledTask> = {}): WorkspaceScheduledTask {
  return {
    id: "scheduled-task-1",
    title: "Morning report",
    agent_id: "agent-1",
    prompt: "Summarize overnight progress",
    recurrence: "daily",
    enabled: true,
    next_run_at: "2026-07-07T09:30:00",
    last_run_at: "",
    expires_at: "2026-07-31T23:59:00",
    created_at: "2026-07-01T00:00:00",
    updated_at: "2026-07-01T00:00:00",
    ...overrides,
  };
}

function scheduledTaskRun(overrides: Partial<WorkspaceScheduledTaskRun> = {}): WorkspaceScheduledTaskRun {
  return {
    id: "scheduled-run-1",
    scheduled_task_id: "scheduled-task-1",
    triggered_at: "2026-07-07T10:00:00",
    status: "triggered",
    task_id: "task-scheduled-run-1",
    error: "",
    ...overrides,
  };
}

describe("TasksView", () => {
  it("opens the selected task detail with grouped activity without the retired board", async () => {
    const tasks = [
      task({ id: "task-1", title: "Build blog", status: "pending" }),
      task({
        id: "task-2",
        parent_id: "task-1",
        title: "Implement frontend",
        status: "completed",
        assigned_to_agent_name: "alice",
      }),
      task({
        id: "task-3",
        parent_id: "task-1",
        title: "Verify quality",
        status: "in_progress",
        assigned_to_agent_name: "bob",
        claimed_by_agent_name: "bob",
        depends_on: ["task-2"],
      }),
    ];
    const taskEvents: WorkspaceTeamEvent[] = [
      {
        seq: 1,
        team_id: "team-1",
        channel: "csgclaw",
        room_id: "room-1",
        type: "task.planned",
        actor_id: "manager",
        actor_agent_name: "manager",
        task_id: "task-1",
        target_id: "",
        target_agent_name: "",
        summary: "Plan parent",
        created_at: "2026-06-01T00:00:00Z",
      },
      {
        seq: 2,
        team_id: "team-1",
        channel: "csgclaw",
        room_id: "room-1",
        type: "task.dispatched",
        actor_id: "manager",
        actor_agent_name: "manager",
        task_id: "task-3",
        target_id: "bob",
        target_agent_name: "bob",
        summary: "Dispatch quality check",
        created_at: "2026-06-01T00:01:00Z",
      },
      {
        seq: 4,
        team_id: "team-1",
        channel: "csgclaw",
        room_id: "room-1",
        type: "task.completed",
        actor_id: "manager",
        actor_agent_name: "manager",
        task_id: "task-1",
        target_id: "",
        target_agent_name: "",
        summary: "Parent done",
        created_at: "2026-06-01T00:03:00Z",
      },
    ];

    render(<TasksView tasks={tasks} taskEvents={taskEvents} selectedTask={tasks[0]} t={t} />);

    expect(screen.queryByRole("heading", { name: "Task board" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Task board" })).not.toBeInTheDocument();

    expect(screen.getByRole("dialog", { name: "Build blog" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Build blog" })).toBeInTheDocument();
    expect(screen.getByText("Dependency flow")).toBeInTheDocument();
    expect(screen.getAllByText("working").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Task").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Child task").length).toBeGreaterThan(0);
    expect(screen.getAllByText("task-3").length).toBeGreaterThan(0);
    expect(screen.getAllByText("task-2").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Implement frontend").length).toBeGreaterThan(0);
    const planNode = screen.getByText("Task planned");
    const childTrigger = screen.getByRole("button", { name: /Verify quality[\s\S]*Collapse/ });
    const completeNode = screen.getByText("Task completed");
    expect(planNode.compareDocumentPosition(childTrigger) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(childTrigger.compareDocumentPosition(completeNode) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    expect(await screen.findByText(/Dispatch quality check/)).toBeInTheDocument();
    expect(screen.getAllByText("Task assigned").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Task claimed").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Target: bob").length).toBeGreaterThan(0);

    fireEvent.click(childTrigger);
    expect(screen.queryByText("Target: bob")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Verify quality[\s\S]*Expand/ }));
    expect(screen.getByText(/Dispatch quality check/)).toBeInTheDocument();
  });

  it("hides unresolved technical ids from parent task metadata", () => {
    const parent = task({
      id: "task-1",
      assignment_id: "codex",
      team_id: "codex",
      team_title: "",
      room_id: "codex",
      room_title: "",
      status: "completed",
      assigned_to: "codex",
      assigned_to_agent_name: "",
      claimed_by: "codex",
      claimed_by_agent_name: "",
    });

    render(<TasksView tasks={[parent]} selectedTask={parent} t={t} />);

    const metadata = screen.getByRole("complementary", { name: "Task info" });
    expect(within(metadata).queryByText("Assignee")).not.toBeInTheDocument();
    expect(within(metadata).queryByText("Claimed by")).not.toBeInTheDocument();
    expect(within(metadata).queryByText("Assign to")).not.toBeInTheDocument();
    expect(within(metadata).queryByText("Room")).not.toBeInTheDocument();
    expect(within(metadata).queryByText("codex")).not.toBeInTheDocument();
  });

  it("creates parent tasks with the CSGClaw channel without exposing channel selection", async () => {
    const onCreateTask = vi.fn();

    render(<TasksView showCreateTaskModal teams={[team()]} onCreateTask={onCreateTask} t={t} />);

    expect(screen.getByRole("dialog", { name: "New task" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Channel type")).not.toBeInTheDocument();
    expect(screen.getByPlaceholderText(/Required/)).toBeInTheDocument();
    expect(screen.getByPlaceholderText(/Optional/)).toBeInTheDocument();

    fireEvent.input(screen.getByLabelText("Title"), { target: { value: "Ship review" } });
    fireEvent.input(screen.getByLabelText("Description"), { target: { value: "Review the release" } });
    fireEvent.click(screen.getByRole("combobox", { name: "Assign to" }));
    fireEvent.click(await screen.findByRole("option", { name: /dev-team/ }));

    const submit = screen.getByRole("button", { name: "Create" });
    await waitFor(() => expect(submit).not.toBeDisabled());
    fireEvent.click(submit);

    await waitFor(() =>
      expect(onCreateTask).toHaveBeenCalledWith({
        assignment_id: "team-1",
        assignment_type: "team",
        team_id: "team-1",
        title: "Ship review",
        body: "Review the release",
        execution_channel: "csgclaw",
      }),
    );
  });

  it("requires title and assignment without generating a title from description", async () => {
    const onCreateTask = vi.fn();

    render(<TasksView showCreateTaskModal teams={[team()]} onCreateTask={onCreateTask} t={t} />);

    const submit = screen.getByRole("button", { name: "Create" });
    expect(submit).not.toBeDisabled();

    fireEvent.click(submit);

    expect(await screen.findByText("Title is required.")).toBeInTheDocument();
    expect(screen.getByText("Choose an assignee.")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Required: add a task title")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("combobox", { name: "Assign to" })).toHaveAttribute("aria-invalid", "true");
    expect(onCreateTask).not.toHaveBeenCalled();

    fireEvent.input(screen.getByPlaceholderText("Required: add a task title"), {
      target: { value: "Review Beta 1 release readiness" },
    });
    fireEvent.input(
      screen.getByPlaceholderText("Optional: add background, target outcome, scope, and acceptance notes"),
      {
        target: { value: "Review Beta 1 release readiness.\nCheck acceptance criteria." },
      },
    );
    fireEvent.click(screen.getByRole("combobox", { name: "Assign to" }));
    fireEvent.click(await screen.findByRole("option", { name: /dev-team/ }));
    expect(screen.queryByText("Title is required.")).not.toBeInTheDocument();
    expect(screen.queryByText("Choose an assignee.")).not.toBeInTheDocument();

    fireEvent.click(submit);

    await waitFor(() =>
      expect(onCreateTask).toHaveBeenCalledWith({
        assignment_id: "team-1",
        assignment_type: "team",
        team_id: "team-1",
        title: "Review Beta 1 release readiness",
        body: "Review Beta 1 release readiness.\nCheck acceptance criteria.",
        execution_channel: "csgclaw",
      }),
    );
  });

  it("creates a task with an explicit title and optional description omitted", async () => {
    const onCreateTask = vi.fn();

    render(<TasksView showCreateTaskModal teams={[team()]} onCreateTask={onCreateTask} t={t} />);

    fireEvent.input(screen.getByLabelText("Title"), { target: { value: "Ship review" } });
    fireEvent.click(screen.getByRole("combobox", { name: "Assign to" }));
    fireEvent.click(await screen.findByRole("option", { name: /dev-team/ }));

    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() =>
      expect(onCreateTask).toHaveBeenCalledWith({
        assignment_id: "team-1",
        assignment_type: "team",
        team_id: "team-1",
        title: "Ship review",
        execution_channel: "csgclaw",
      }),
    );
  });

  it("does not render the retired board on task detail routes", () => {
    render(<TasksView activeView="tasks" tasks={[]} t={t} />);
    expect(screen.queryByRole("heading", { name: "Task board" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Task board" })).not.toBeInTheDocument();
    expect(screen.queryByText("No tasks")).not.toBeInTheDocument();
  });

  it("keeps the scheduled task create action without the ordinary board action", () => {
    const onOpenCreateTaskModal = vi.fn();
    const onOpenCreateScheduledTaskModal = vi.fn();
    render(
      <TasksView
        onOpenCreateTaskModal={onOpenCreateTaskModal}
        onOpenCreateScheduledTaskModal={onOpenCreateScheduledTaskModal}
        t={t}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "New scheduled task" }));
    expect(onOpenCreateScheduledTaskModal).toHaveBeenCalledTimes(1);
    expect(onOpenCreateTaskModal).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "New task" })).not.toBeInTheDocument();
  });

  it("shows only the task form in the task create dialog", () => {
    render(<TasksView showCreateTaskModal agents={[agent()]} teams={[team()]} t={t} />);

    expect(screen.getByRole("dialog", { name: "New task" })).toBeInTheDocument();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog", { name: "New scheduled task" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Title")).toBeInTheDocument();
    expect(screen.getByLabelText("Description")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Assign to" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Prompt")).not.toBeInTheDocument();
  });

  it("shows only the scheduled-task form in the scheduled create dialog", () => {
    render(<TasksView showCreateScheduledTaskModal agents={[agent()]} teams={[team()]} t={t} />);

    expect(screen.getByRole("dialog", { name: "New scheduled task" })).toBeInTheDocument();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog", { name: "New task" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Prompt")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Schedule" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Description")).not.toBeInTheDocument();
  });

  it("accepts consecutive characters in the task create text fields", async () => {
    const user = userEvent.setup();

    render(<TasksView showCreateTaskModal agents={[agent()]} teams={[team()]} t={t} />);

    await user.type(screen.getByLabelText("Title"), "AB");
    await user.type(screen.getByLabelText("Description"), "CD");

    expect(screen.getByLabelText("Title")).toHaveValue("AB");
    expect(screen.getByLabelText("Description")).toHaveValue("CD");
  });

  it("selects an interval unit from the scheduled task form with the keyboard", async () => {
    const user = userEvent.setup();
    render(<TasksView showCreateScheduledTaskModal agents={[agent()]} t={t} />);

    await user.click(screen.getByRole("button", { name: t("scheduledTaskRecurrenceLabel") }));
    await user.click(screen.getByRole("option", { name: t("scheduledTaskRecurrenceInterval") }));

    const unit = screen.getByRole("combobox", { name: t("scheduledTaskIntervalUnitLabel") });
    unit.focus();
    await user.keyboard("{ArrowDown}");
    const options = within(screen.getByRole("listbox")).getAllByRole("option");
    expect(options.map((option) => option.textContent)).toEqual([
      t("scheduledTaskIntervalMinute"),
      t("scheduledTaskIntervalHour"),
      t("scheduledTaskIntervalDay"),
    ]);
    await user.keyboard("{Home}{Enter}");

    expect(unit).toHaveTextContent(t("scheduledTaskIntervalMinute"));
    expect(unit).toHaveFocus();
  });

  it("offers seven schedule types and clears a selected effective period when switched to once", async () => {
    const user = userEvent.setup();
    render(<TasksView showCreateScheduledTaskModal agents={[agent()]} t={t} />);
    await user.type(screen.getByLabelText("Title"), "AB");
    await user.type(screen.getByLabelText("Prompt"), "CD");

    await user.click(screen.getByRole("button", { name: "Schedule" }));
    expect(within(screen.getByRole("listbox", { name: "Schedule" })).getAllByRole("option")).toHaveLength(7);
    await user.click(screen.getByRole("option", { name: "Daily" }));
    const effective = createTranslator("en")("scheduledTaskEffectiveLabel");
    const forever = createTranslator("en")("scheduledTaskEffectiveForever");
    await user.click(screen.getByRole("button", { name: effective }));
    const dates = screen.getAllByRole("gridcell");
    await user.click(dates[12]);
    await user.click(dates[15]);
    expect(screen.getByRole("button", { name: effective })).not.toHaveTextContent(forever);

    await user.click(screen.getByRole("button", { name: "Schedule" }));
    await user.click(screen.getByRole("option", { name: "Does not repeat" }));
    expect(screen.queryByRole("button", { name: effective })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Schedule" }));
    await user.click(screen.getByRole("option", { name: "Daily" }));
    expect(screen.getByRole("button", { name: effective })).toHaveTextContent(forever);
    expect(screen.getByLabelText("Title")).toHaveValue("AB");
    expect(screen.getByLabelText("Prompt")).toHaveValue("CD");
  });

  it("captures task form values before passing deferred state updaters", () => {
    const draft: TaskCreateDraft = { assignee: "", description: "", title: "" };
    const updates: Array<SetStateAction<TaskCreateDraft>> = [];

    render(
      <TaskCreateDialog
        assignmentOptions={[]}
        busy={false}
        draft={draft}
        error=""
        errors={{}}
        onChange={(update) => updates.push(update)}
        onClearError={vi.fn()}
        onSubmit={vi.fn()}
        open
        t={t}
      />,
    );

    fireEvent.input(screen.getByLabelText("Title"), { target: { value: "Task title" } });
    fireEvent.input(screen.getByLabelText("Description"), { target: { value: "Task description" } });

    expect(applyStateAction(updates[0], draft)).toEqual({ ...draft, title: "Task title" });
    expect(applyStateAction(updates[1], draft)).toEqual({ ...draft, description: "Task description" });
  });

  it("captures scheduled-task values before passing deferred state updaters", () => {
    const draft: ScheduledTaskFormDraft = {
      agentID: "",
      onceAt: "",
      startsDate: "",
      expiresDate: "",
      intervalValue: 1,
      intervalUnit: "hour",
      weekdays: [],
      monthDays: [],
      month: 1,
      day: 1,
      prompt: "",
      recurrence: "once",
      time: "",
      title: "",
    };
    const updates: Array<SetStateAction<ScheduledTaskFormDraft>> = [];

    render(
      <ScheduledTaskFormFields
        draft={draft}
        errors={{}}
        onChange={(update) => updates.push(update)}
        onClearError={vi.fn()}
        scheduledAgentOptions={[]}
        t={t}
      />,
    );

    fireEvent.input(screen.getByLabelText("Title"), { target: { value: "Scheduled title" } });
    fireEvent.input(screen.getByLabelText("Prompt"), { target: { value: "Scheduled prompt" } });

    expect(applyStateAction(updates[0], draft)).toEqual({ ...draft, title: "Scheduled title" });
    expect(applyStateAction(updates[1], draft)).toEqual({ ...draft, prompt: "Scheduled prompt" });
  });

  it("does not show planner as the current worker after a parent task is completed", () => {
    const tasks = [
      task({
        id: "task-1",
        title: "Build blog",
        status: "completed",
        assigned_to_agent_name: "planner",
      }),
      task({
        id: "task-2",
        parent_id: "task-1",
        title: "Implement frontend",
        status: "completed",
        assigned_to_agent_name: "alice",
      }),
    ];

    render(<TasksView tasks={tasks} selectedTask={tasks[0]} t={t} />);

    expect(screen.getByRole("dialog", { name: "Build blog" })).toBeInTheDocument();
    expect(screen.queryByTitle("planner done")).not.toBeInTheDocument();
  });

  it("focuses the invalid field and discards edits on cancel", async () => {
    const user = userEvent.setup();
    const item = scheduledTask();
    const close = vi.fn();
    const save = vi.fn();
    render(
      <TasksView
        agents={[agent()]}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        activeView="scheduled"
        editingScheduledTaskID={item.id}
        onCloseEditScheduledTaskModal={close}
        onEditScheduledTask={save}
        t={t}
      />,
    );
    const title = screen.getByDisplayValue("Morning report");
    await user.clear(title);
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(title).toHaveAttribute("aria-invalid", "true");
    expect(title).toHaveFocus();
    await user.type(title, "Draft");
    expect(title).not.toHaveAttribute("aria-invalid", "true");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(close).toHaveBeenCalledOnce();
    expect(save).not.toHaveBeenCalled();
    expect(item.title).toBe("Morning report");
  });

  it("edits an existing scheduled task from the detail pane", async () => {
    const onOpenEditScheduledTaskModal = vi.fn();
    const onEditScheduledTask = vi.fn();
    const agents = [agent(), agent({ id: "agent-2", name: "Worker Two" })];
    const item = scheduledTask();

    const view = (
      <TasksView
        agents={agents}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        activeView="scheduled"
        onOpenEditScheduledTaskModal={onOpenEditScheduledTaskModal}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />
    );

    const { rerender } = render(view);

    fireEvent.click(screen.getByRole("button", { name: "Edit" }));

    expect(onOpenEditScheduledTaskModal).toHaveBeenCalledWith(item.id);

    rerender(<TasksView {...view.props} editingScheduledTaskID={item.id} />);

    expect(screen.getByRole("dialog", { name: "Edit scheduled task" })).toBeInTheDocument();
    expect(screen.getByDisplayValue("Morning report")).toBeInTheDocument();
    expect(screen.getByDisplayValue("Summarize overnight progress")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Time" })).toHaveTextContent("09:30");

    fireEvent.input(screen.getByLabelText("Title"), { target: { value: "Updated report" } });
    fireEvent.input(screen.getByLabelText("Prompt"), { target: { value: "Write the updated report" } });
    fireEvent.click(screen.getByRole("combobox", { name: "Assign to" }));
    fireEvent.click(await screen.findByRole("option", { name: /Worker Two/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(onEditScheduledTask).toHaveBeenCalledWith(item.id, {
        title: "Updated report",
        agent_id: "agent-2",
        prompt: "Write the updated report",
      }),
    );
  });

  it("reactivates a completed one-time scheduled task when editing in a new run time", async () => {
    const onEditScheduledTask = vi.fn();
    const agents = [agent()];
    const item = scheduledTask({
      enabled: false,
      next_run_at: "",
      expires_at: "2099-01-01T00:00:00Z",
      recurrence: "once",
    });

    render(
      <TasksView
        agents={agents}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        editingScheduledTaskID={item.id}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />,
    );

    await selectScheduleTime("Date", 10, 15);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(onEditScheduledTask).toHaveBeenCalledWith(
        item.id,
        expect.objectContaining({
          recurrence: "once",
          next_run_at: expect.any(String),
          enabled: true,
        }),
      ),
    );
    expect(onEditScheduledTask.mock.calls[0][1]).not.toHaveProperty("starts_at");
    expect(onEditScheduledTask.mock.calls[0][1]).not.toHaveProperty("expires_at");
  });

  it("lets an existing one-time task extend or clear its cutoff", async () => {
    const onEditScheduledTask = vi.fn();
    const item = scheduledTask({
      recurrence: "once",
      next_run_at: new Date(2027, 0, 3, 16).toISOString(),
      expires_at: new Date(2027, 0, 3, 17).toISOString(),
    });
    render(
      <TasksView
        agents={[agent()]}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        editingScheduledTaskID={item.id}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />,
    );
    await selectScheduleTime("Date", 18, 30);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(screen.getByText(t("scheduledTaskEffectiveRangeNoRun"))).toBeInTheDocument();
    expect(onEditScheduledTask).not.toHaveBeenCalled();

    await selectScheduleTime(t("scheduledTaskEffectiveLabel"), 19, 0);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(onEditScheduledTask).toHaveBeenLastCalledWith(
      item.id,
      expect.objectContaining({
        next_run_at: new Date(2027, 0, 3, 18, 30).toISOString(),
        expires_at: new Date(2027, 0, 3, 19).toISOString(),
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: t("scheduledTaskEffectiveLabel") }));
    fireEvent.click(screen.getByRole("button", { name: t("scheduledTaskEffectiveForever") }));
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(onEditScheduledTask).toHaveBeenLastCalledWith(item.id, expect.objectContaining({ expires_at: null }));
  });

  it("keeps a task disabled when clearing the start date leaves the next run unchanged", () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    try {
      vi.setSystemTime(new Date("2026-11-27T12:42:00Z"));
      const onEditScheduledTask = vi.fn();
      const item = scheduledTask({
        enabled: false,
        recurrence: "interval",
        starts_at: "2026-11-26T00:00:00Z",
        expires_at: "",
        next_run_at: "2026-11-27T13:30:00Z",
        schedule: {
          clock: "09:00",
          time_zone: "UTC",
          interval_minutes: 60,
          weekdays: [],
          month_days: [],
          month: 0,
          day: 0,
        },
      });
      render(
        <TasksView
          agents={[agent()]}
          scheduledTasks={[item]}
          selectedScheduledTaskID={item.id}
          editingScheduledTaskID={item.id}
          onEditScheduledTask={onEditScheduledTask}
          t={t}
        />,
      );

      fireEvent.click(screen.getByRole("button", { name: t("scheduledTaskEffectiveLabel") }));
      fireEvent.click(screen.getByRole("option", { name: t("scheduledTaskEffectiveForever") }));
      fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

      expect(onEditScheduledTask).toHaveBeenCalledWith(item.id, expect.objectContaining({ starts_at: null }));
      expect(onEditScheduledTask.mock.calls[0][1]).not.toHaveProperty("enabled");
      expect(onEditScheduledTask.mock.calls[0][1]).not.toHaveProperty("next_run_at");
    } finally {
      vi.useRealTimers();
    }
  });

  it("reactivates a disabled scheduled task at the edited time in its saved time zone", async () => {
    const onEditScheduledTask = vi.fn();
    const agents = [agent()];
    const item = scheduledTask({
      enabled: false,
      next_run_at: "2026-07-07T09:30:00Z",
      starts_at: "2026-01-01T03:15:00Z",
      expires_at: "2099-01-01T07:00:00Z",
      recurrence: "daily",
      schedule: {
        clock: "17:30",
        time_zone: "Asia/Shanghai",
        interval_minutes: 60,
        weekdays: [],
        month_days: [],
        month: 0,
        day: 0,
      },
    });

    render(
      <TasksView
        agents={agents}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        editingScheduledTaskID={item.id}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />,
    );

    await selectScheduleTime("Time", 10, 15);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() =>
      expect(onEditScheduledTask).toHaveBeenCalledWith(
        item.id,
        expect.objectContaining({
          next_run_at: expect.stringMatching(/T02:15:00\.000Z$/),
          schedule_detail: expect.objectContaining({ clock: "10:15", time_zone: "Asia/Shanghai" }),
          enabled: true,
        }),
      ),
    );
    expect(onEditScheduledTask.mock.calls[0][1]).not.toHaveProperty("starts_at");
    expect(onEditScheduledTask.mock.calls[0][1]).not.toHaveProperty("expires_at");
  });

  it("checks a new run time against the original expiry time", async () => {
    const onEditScheduledTask = vi.fn();
    const item = scheduledTask({
      recurrence: "daily",
      starts_at: "2099-01-01T01:00:00Z",
      next_run_at: "2099-01-01T02:30:00Z",
      expires_at: "2099-01-01T03:00:00Z",
      schedule: {
        clock: "10:30",
        time_zone: "Asia/Shanghai",
        interval_minutes: 60,
        weekdays: [],
        month_days: [],
        month: 0,
        day: 0,
      },
    });
    render(
      <TasksView
        agents={[agent()]}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        editingScheduledTaskID={item.id}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />,
    );

    await selectScheduleTime("Time", 12, 0);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(screen.getByText(t("scheduledTaskEffectiveRangeNoRun"))).toBeInTheDocument();
    expect(onEditScheduledTask).not.toHaveBeenCalled();
  });

  it("saves metadata for a valid interval above 999 minutes", () => {
    const onEditScheduledTask = vi.fn();
    const item = scheduledTask({
      recurrence: "interval",
      schedule: { interval_minutes: 1001, weekdays: [], month_days: [], month: 0, day: 0 },
    });
    render(
      <TasksView
        agents={[agent()]}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        editingScheduledTaskID={item.id}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(onEditScheduledTask).toHaveBeenCalledWith(item.id, {
      title: item.title,
      agent_id: item.agent_id,
      prompt: item.prompt,
    });
  });

  it("allows daily scheduled task edits with only a time", async () => {
    const onEditScheduledTask = vi.fn();
    const agents = [agent()];
    const item = scheduledTask({
      enabled: false,
      next_run_at: "",
      expires_at: "",
      recurrence: "once",
    });
    const now = new Date();
    const target = new Date(now.getTime() + 5 * 60 * 1000);
    const expected = new Date(
      now.getFullYear(),
      now.getMonth(),
      now.getDate(),
      target.getHours(),
      target.getMinutes(),
      0,
      0,
    );
    if (expected.getTime() <= now.getTime()) {
      expected.setDate(expected.getDate() + 1);
    }

    render(
      <TasksView
        agents={agents}
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        editingScheduledTaskID={item.id}
        onEditScheduledTask={onEditScheduledTask}
        t={t}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Schedule" }));
    fireEvent.click(await screen.findByRole("option", { name: "Daily" }));
    await selectScheduleTime("Time", target.getHours(), target.getMinutes());
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));

    expect(screen.queryByText("Choose a date.")).not.toBeInTheDocument();
    expect(onEditScheduledTask).toHaveBeenCalledWith(
      item.id,
      expect.objectContaining({
        recurrence: "daily",
        next_run_at: expected.toISOString(),
        enabled: true,
      }),
    );
  });

  it("previews the latest result and opens each run's detail and history on selection", () => {
    const generatedTask = task({
      id: "task-scheduled-run-2",
      title: "Generated report",
      body: "Generated task body",
      assignment_type: "agent",
      assignment_id: "agent-1",
      team_id: "",
      created_by: "scheduler",
      status: "completed",
      room_id: "room-latest",
      result:
        "### Build passed\n\n- **Tests**\n- [Report](https://example.com/report)\n\n| Check | Status |\n| --- | --- |\n| Build | Passed |",
    });
    const olderTask = task({
      ...generatedTask,
      id: "task-scheduled-run-1",
      room_id: "room-older",
      result: "Earlier result",
    });
    const runs = [
      scheduledTaskRun({ id: "scheduled-run-2", task_id: generatedTask.id, triggered_at: "2026-07-08T10:00:00" }),
      scheduledTaskRun(),
    ];
    const onOpenConversation = vi.fn();

    render(
      <TasksView
        activeView="scheduled"
        tasks={[olderTask, generatedTask]}
        scheduledTasks={[scheduledTask()]}
        scheduledTaskRuns={runs}
        onOpenConversation={onOpenConversation}
        t={t}
      />,
    );

    expect(screen.queryByRole("dialog", { name: "Generated task detail" })).not.toBeInTheDocument();
    expect(screen.queryByText("Generated report")).not.toBeInTheDocument();
    const latestResult = within(screen.getByRole("heading", { name: "Latest run result" }).parentElement!);
    expect(latestResult.getByRole("heading", { name: "Build passed", level: 3 })).toBeInTheDocument();
    expect(latestResult.getByRole("list")).toHaveTextContent("Tests");
    expect(latestResult.getByText("Tests").tagName).toBe("STRONG");
    expect(latestResult.getByRole("link", { name: "Report" })).toHaveAttribute("href", "https://example.com/report");
    expect(latestResult.getByRole("table")).toHaveTextContent("Passed");

    fireEvent.click(screen.getAllByRole("button", { name: "View details" })[0]);
    expect(screen.queryByRole("dialog", { name: "Generated report" })).not.toBeInTheDocument();
    const detail = within(screen.getByRole("dialog", { name: "Generated task detail" }));
    expect(detail.getByRole("heading", { name: "Result" }).parentElement).toHaveTextContent("Build passed");
    expect(screen.getByText("Generated task body")).toBeInTheDocument();
    expect(detail.getByRole("button", { name: t("scheduledTaskCopyRunID") })).toBeInTheDocument();
    fireEvent.click(detail.getByRole("button", { name: "View conversation" }));
    expect(onOpenConversation).toHaveBeenLastCalledWith("room-latest");

    const olderRun = screen.getAllByRole("button", { name: "View details" })[1].parentElement!;
    fireEvent.click(within(olderRun).getByRole("button", { name: "View conversation" }));
    expect(onOpenConversation).toHaveBeenLastCalledWith("room-older");
  });

  it("opens the cited source in the latest run result and returns focus on close", async () => {
    const generatedTask = task({
      assignment_type: "agent",
      assignment_id: "agent-1",
      status: "completed",
      result: 'Build passed ([Build report.pdf][1]).\n\n[1]: "All checks passed."',
    });
    const user = userEvent.setup();
    const translate = createTranslator("en");
    render(
      <TasksView
        activeView="scheduled"
        tasks={[generatedTask]}
        scheduledTasks={[scheduledTask()]}
        scheduledTaskRuns={[scheduledTaskRun({ task_id: generatedTask.id })]}
        t={translate}
      />,
    );

    const citation = screen.getByRole("button", { name: "View citation: Build report.pdf" });
    citation.focus();
    await user.keyboard("{Enter}");
    const source = screen.getByRole("dialog", { name: "Source" });
    expect(source).toHaveTextContent("Build report.pdf");
    expect(source).toHaveTextContent("All checks passed.");

    await user.keyboard("{Escape}");
    await waitFor(() => expect(citation).toHaveFocus());
    expect(screen.queryByRole("dialog", { name: "Source" })).not.toBeInTheDocument();
  });

  it("opens failed run details even when no task was created", () => {
    render(
      <TasksView
        activeView="scheduled"
        scheduledTasks={[scheduledTask()]}
        scheduledTaskRuns={[scheduledTaskRun({ status: "failed", task_id: "", error: "Executor offline" })]}
        t={t}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "View details" }));
    const dialog = within(screen.getByRole("dialog", { name: "Generated task detail" }));
    expect(dialog.getByText("Executor offline")).toBeInTheDocument();
    expect(dialog.queryByRole("button", { name: "View conversation" })).not.toBeInTheDocument();
  });

  it("warns instead of navigating when a scheduled run room no longer exists", () => {
    const onOpenConversation = vi.fn();
    const generatedTask = task({
      id: "task-scheduled-run-1",
      title: "Generated report",
      assignment_type: "agent",
      assignment_id: "agent-1",
      agent_id: "agent-1",
      room_id: "room-deleted",
      status: "completed",
    } as Partial<WorkspaceTask>);

    render(
      <TasksView
        activeView="scheduled"
        tasks={[generatedTask]}
        rooms={[]}
        scheduledTasks={[scheduledTask()]}
        scheduledTaskRuns={[scheduledTaskRun()]}
        selectedScheduledTaskID="scheduled-task-1"
        onOpenConversation={onOpenConversation}
        t={t}
      />,
    );

    expect(screen.queryByRole("button", { name: "View conversation" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "View details" }));
    const detail = within(screen.getByRole("dialog", { name: "Generated task detail" }));
    expect(detail.queryByRole("button", { name: "View conversation" })).not.toBeInTheDocument();
    expect(detail.getByText(t("scheduledTaskRunConversationUnavailable"))).toBeInTheDocument();
    expect(onOpenConversation).not.toHaveBeenCalled();
  });

  it("walks across a calendar month with one keyboard tab stop", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    render(<CalendarMonth value="2026-12-31" onSelect={onSelect} t={t} />);

    const selected = screen.getByRole("gridcell", { name: "2026-12-31" });
    expect(selected.tabIndex).toBe(0);
    expect(screen.getAllByRole("gridcell").filter((cell) => cell.tabIndex === 0)).toHaveLength(1);
    selected.focus();
    await user.keyboard("{ArrowRight}");
    await waitFor(() => expect(screen.getByRole("gridcell", { name: "2027-01-01" })).toHaveFocus());
    await user.keyboard("{End}");
    expect(screen.getByRole("gridcell", { name: "2027-01-03" })).toHaveFocus();
    await user.keyboard("{Home}");
    await waitFor(() => expect(screen.getByRole("gridcell", { name: "2026-12-28" })).toHaveFocus());
    await user.keyboard("{Enter}");
    expect(onSelect).toHaveBeenCalledWith("2026-12-28");
  });

  it("shows an unavailable receipt without silently selecting another schedule", () => {
    render(
      <TasksView
        activeView="scheduled"
        scheduledTasks={[scheduledTask()]}
        selectedScheduledTaskID="missing"
        scheduledTaskLinkID="missing"
        t={t}
      />,
    );
    expect(screen.getByText(t("scheduledTaskLinkMissing"))).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Morning report" })).not.toBeInTheDocument();
  });

  it("hides the generated task detail area when there are no run records", () => {
    render(
      <TasksView
        activeView="scheduled"
        scheduledTasks={[scheduledTask()]}
        selectedScheduledTaskID="scheduled-task-1"
        t={t}
      />,
    );

    expect(screen.queryByRole("dialog", { name: "Generated task detail" })).not.toBeInTheDocument();
    expect(screen.queryByText("Select a run record to inspect the generated task.")).not.toBeInTheDocument();
  });

  it("preserves an explicit run selection on refresh and clears it when switching schedules", () => {
    const firstTask = task({ id: "task-scheduled-run-1", title: "First generated report" });
    const secondTask = task({ id: "task-scheduled-run-2", title: "Second generated report" });
    const props = {
      activeView: "scheduled" as const,
      tasks: [firstTask, secondTask],
      scheduledTasks: [scheduledTask(), scheduledTask({ id: "scheduled-task-2", title: "Weekly report" })],
      selectedScheduledTaskID: "scheduled-task-1",
      t,
    };
    const { rerender } = render(<TasksView {...props} scheduledTaskRuns={[scheduledTaskRun()]} />);

    rerender(<TasksView {...props} scheduledTaskRuns={[scheduledTaskRun()]} />);
    expect(screen.queryByRole("dialog", { name: "Generated task detail" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "View details" }));
    const refreshedRuns = [scheduledTaskRun({ id: "scheduled-run-2", task_id: secondTask.id }), scheduledTaskRun()];
    rerender(<TasksView {...props} scheduledTaskRuns={refreshedRuns} />);
    expect(
      within(screen.getByRole("dialog", { name: "Generated task detail" })).getByText(firstTask.title),
    ).toBeInTheDocument();
    fireEvent.click(
      within(screen.getByRole("dialog", { name: "Generated task detail" })).getByRole("button", { name: "Close" }),
    );

    fireEvent.click(screen.getAllByRole("button", { name: "View details" })[0]);
    expect(
      within(screen.getByRole("dialog", { name: "Generated task detail" })).getByText(secondTask.title),
    ).toBeInTheDocument();

    rerender(<TasksView {...props} selectedScheduledTaskID="scheduled-task-2" scheduledTaskRuns={[]} />);
    expect(screen.queryByRole("dialog", { name: "Generated task detail" })).not.toBeInTheDocument();

    rerender(<TasksView {...props} scheduledTaskRuns={refreshedRuns} />);
    expect(screen.queryByRole("dialog", { name: "Generated task detail" })).not.toBeInTheDocument();
  });

  it("shows live status for unselected schedules without blocking the selected schedule", () => {
    const schedules = [
      scheduledTask(),
      scheduledTask({ id: "weekly", title: "Weekly report" }),
      scheduledTask({ id: "paused", title: "Paused report", enabled: false }),
    ];
    const runs = [scheduledTaskRun({ scheduled_task_id: "weekly" })];
    const props = {
      scheduledTasks: schedules,
      selectedScheduledTaskID: "scheduled-task-1",
      allScheduledTaskRuns: runs,
      t,
    };
    const view = render(<TasksView {...props} />);

    expect(
      within(screen.getByRole("button", { name: /Morning report/, pressed: true })).getByText("Enabled"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("button", { name: /Weekly report/, pressed: false })).getByText("Running"),
    ).toBeInTheDocument();
    expect(within(screen.getByRole("button", { name: /Paused report/ })).getByText("Disabled")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Run now" })).toBeEnabled();

    view.rerender(<TasksView {...props} tasks={[task({ id: runs[0].task_id, status: "completed" })]} />);
    expect(within(screen.getByRole("button", { name: /Weekly report/ })).getByText("Enabled")).toBeInTheDocument();

    view.rerender(<TasksView {...props} allScheduledTaskRuns={[{ ...runs[0], status: "failed" }]} />);
    expect(within(screen.getByRole("button", { name: /Weekly report/ })).getByText("Failed")).toBeInTheDocument();
  });

  it("disables run now as soon as a scheduled run is triggered", () => {
    render(
      <TasksView
        activeView="scheduled"
        scheduledTasks={[scheduledTask()]}
        scheduledTaskRuns={[scheduledTaskRun()]}
        selectedScheduledTaskID="scheduled-task-1"
        t={t}
      />,
    );

    expect(screen.getByRole("button", { name: /Task running/ })).toBeDisabled();
  });

  it("localizes deleted-agent scheduled run errors", () => {
    render(
      <TasksView
        activeView="scheduled"
        scheduledTasks={[scheduledTask()]}
        scheduledTaskRuns={[
          scheduledTaskRun({
            error: 'agent "agent-uh4x2l" not found',
            status: "failed",
            task_id: "",
          }),
        ]}
        selectedScheduledTaskID="scheduled-task-1"
        t={t}
      />,
    );

    expect(
      screen.getByText(
        "The assigned agent was deleted or no longer exists. Choose another agent before running again.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText('agent "agent-uh4x2l" not found')).not.toBeInTheDocument();
  });

  it("confirms before deleting a scheduled task", async () => {
    const onDeleteScheduledTask = vi.fn();
    const item = scheduledTask();

    render(
      <TasksView
        scheduledTasks={[item]}
        selectedScheduledTaskID={item.id}
        activeView="scheduled"
        onDeleteScheduledTask={onDeleteScheduledTask}
        t={t}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "Delete" }));

    expect(screen.getByRole("dialog", { name: "Delete" })).toBeInTheDocument();
    expect(
      screen.getByText('Delete scheduled task "Morning report"? This action cannot be undone.'),
    ).toBeInTheDocument();
    expect(onDeleteScheduledTask).not.toHaveBeenCalled();

    const deleteButtons = screen.getAllByRole("button", { name: "Delete" });
    fireEvent.click(deleteButtons[deleteButtons.length - 1]);

    await waitFor(() => expect(onDeleteScheduledTask).toHaveBeenCalledWith(item.id));
  });
});

it("returns from a selected schedule to the focused natural-language start panel", async () => {
  const user = userEvent.setup();
  const send = vi.fn().mockResolvedValue(true);
  render(
    <TasksView
      t={createTranslator("zh")}
      scheduledTasks={[scheduledTask()]}
      selectedScheduledTaskID="scheduled-task-1"
      onSendTextToManager={send}
    />,
  );
  expect(screen.queryByRole("textbox", { name: "定时任务描述" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "用一句话建" }));
  expect(screen.getByRole("textbox", { name: "定时任务描述" })).toHaveFocus();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
});
it("includes Manager in the searchable manual executor picker", async () => {
  const user = userEvent.setup();
  render(
    <TasksView
      t={createTranslator("zh")}
      showCreateScheduledTaskModal
      agents={[
        { id: "agent-manager", name: "Manager", role: "manager", avatar: "avatar/manager.png" },
        { id: "agent-linda", name: "Linda", role: "worker" },
      ]}
    />,
  );
  const dialog = screen.getByRole("dialog");
  await user.click(within(dialog).getByRole("combobox", { name: "指派给" }));
  expect(screen.getByRole("option", { name: /Manager/ })).toBeInTheDocument();
  await user.click(screen.getByRole("option", { name: /Manager/ }));
  expect(within(dialog).getByRole("combobox", { name: "指派给" })).toHaveTextContent("Manager");
});
