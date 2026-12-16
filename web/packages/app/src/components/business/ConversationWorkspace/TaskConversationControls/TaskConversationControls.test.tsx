import { MemoryRouter, useLocation } from "react-router-dom";
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TaskConversationControls } from "./TaskConversationControls";
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import type { IMConversation, IMMessage } from "@/models/conversations";

const conversation: IMConversation = {
  id: "task-1",
  is_direct: true,
  members: ["u-admin", "u-dev"],
  messages: [],
  configuration: { workspace_dir: "/project", execution_mode: "read-only" },
};
const agent = { id: "agent-dev", user_id: "u-dev", name: "Developer", runtime_kind: "codex" as const };
const t = (key: string) => key;

describe("task conversation controls", () => {
  it.each([
    { repository: undefined, label: "project" },
    { repository: "acme/demo", label: "Scion · acme/demo" },
  ])("shows the direct chat workspace without a repository picker ($label)", ({ repository, label }) => {
    const controller = {
      ready: true,
      sidebarProps: {},
      taskEntry: { isWorking: () => false },
    } as unknown as WorkspaceController;
    render(
      <WorkspaceControllerProvider controller={controller}>
        <TaskConversationControls
          conversation={{ ...conversation, scion_repository: repository }}
          agents={[agent]}
          participants={[]}
          t={t}
        />
      </WorkspaceControllerProvider>,
    );
    expect(screen.getByLabelText("iaWorkdirTitle")).toHaveTextContent(label);
    expect(screen.queryByRole("button", { name: "taskScionRepository" })).not.toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "iaModelTitle" })).toBeEnabled();
  });

  it("shows the new task icon and focus hint after context, and carries the agent and configuration", async () => {
    const onNewTask = vi.fn();
    const props = { agents: [agent], participants: [], t, onNewTask };
    const { rerender } = render(<TaskConversationControls {...props} conversation={conversation} />);
    expect(screen.queryByRole("button", { name: "taskEntryNew" })).not.toBeInTheDocument();

    rerender(
      <TaskConversationControls
        {...props}
        conversation={{ ...conversation, messages: [{ id: "message-1", sender_id: "u-admin", content: "Hello" }] }}
      />,
    );
    const newTask = screen.getByRole("button", { name: "taskEntryNew" });
    const context = screen.getByRole("button", { name: "contextCompactContext" });
    expect(context.compareDocumentPosition(newTask) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(newTask.querySelector("svg")).toHaveClass("lucide-square-pen");
    fireEvent.focus(newTask);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("taskEntryNew");
    fireEvent.click(newTask);
    expect(onNewTask).toHaveBeenCalledExactlyOnceWith(agent.id, conversation.configuration);

    rerender(<TaskConversationControls {...props} conversation={{ ...conversation, id: "task-2" }} />);
    expect(screen.queryByRole("button", { name: "taskEntryNew" })).not.toBeInTheDocument();
  });

  it("hides directory, model, reasoning and execution mode controls in collaboration", () => {
    render(
      <TaskConversationControls
        conversation={{ ...conversation, is_direct: false }}
        agents={[agent]}
        participants={[]}
        t={t}
      />,
    );
    expect(screen.queryByLabelText("iaWorkdirTitle")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("iaModelTitle")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("iaReasoningTitle")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("iaRunModeTitle")).not.toBeInTheDocument();
  });
  it.each([undefined, {}])("does not label a legacy room as a shared workspace (%s)", (configuration) => {
    render(
      <TaskConversationControls
        conversation={{ ...conversation, is_direct: false, type: "on_demand", configuration }}
        agents={[{ ...agent, runtime_options: { local_workspace_dir: "/member-private" } }]}
        participants={[]}
        t={t}
      />,
    );
    expect(screen.queryByLabelText("iaWorkdirTitle")).not.toBeInTheDocument();
  });
  it("shows the saved shared directory for a new collaboration room", async () => {
    render(
      <TaskConversationControls
        conversation={{ ...conversation, is_direct: false, type: "on_demand" }}
        agents={[agent]}
        participants={[]}
        t={t}
      />,
    );
    fireEvent.focus(screen.getByLabelText("iaWorkdirTitle"));
    expect(await screen.findByRole("tooltip")).toHaveTextContent("/project");
  });
  it("does not count room events as a chat", () => {
    render(
      <TaskConversationControls
        conversation={{ ...conversation, messages: [{ kind: "event", content: "Room created" }] }}
        agents={[agent]}
        participants={[]}
        t={t}
        onNewTask={vi.fn()}
      />,
    );
    expect(screen.queryByRole("button", { name: "taskEntryNew" })).not.toBeInTheDocument();
  });

  it("counts an attachment without text as a chat message", () => {
    const message: IMMessage = {
      content: "",
      attachments: [
        {
          id: "attachment-1",
          name: "report.txt",
          kind: "file",
          media_type: "text/plain",
          size_bytes: 1,
          sha256: "test",
          created_at: "2026-10-20T10:00:00Z",
          download_url: "api/v1/attachments/attachment-1",
        },
      ],
    };
    render(
      <TaskConversationControls
        conversation={{ ...conversation, messages: [message] }}
        agents={[agent]}
        participants={[]}
        t={t}
        onNewTask={vi.fn()}
      />,
    );
    expect(screen.getByRole("button", { name: "taskEntryNew" })).toBeInTheDocument();
  });
});

it("does not carry a shared workspace into a private task", async () => {
  const onNewTask = vi.fn();
  render(
    <TaskConversationControls
      conversation={{
        ...conversation,
        type: "on_demand",
        is_direct: false,
        collaboration_guide: "Original team rules",
        messages: [{ content: "Work", sender_id: "u-admin" }],
      }}
      agents={[agent]}
      participants={[]}
      t={t}
      onNewTask={onNewTask}
    />,
  );
  expect(screen.queryByRole("button", { name: "teamGuideTab" })).not.toBeInTheDocument();
  fireEvent.focus(screen.getByLabelText("iaWorkdirTitle"));
  expect(await screen.findByRole("tooltip")).toHaveTextContent("/project");
  fireEvent.click(screen.getByRole("button", { name: "taskEntryNew" }));
  expect(onNewTask).toHaveBeenCalledExactlyOnceWith();
});

it("disables new cloud tasks while work is pending and preserves the remote target", () => {
  const cloudRoom: IMConversation = {
    ...conversation,
    created_by: "u-admin",
    cloud_agent: { agent_id: "agt_cloud", connection_id: "conn", user_id: "user-cloud" },
    members: ["u-admin", "user-cloud"],
    messages: [{ id: "job", sender_id: "u-admin", content: "work" }],
  };
  function Location() {
    const location = useLocation();
    return <span data-testid="cloud-location">{location.pathname + location.search}</span>;
  }
  const { rerender } = render(
    <MemoryRouter>
      <TaskConversationControls conversation={cloudRoom} agents={[]} participants={[]} t={t} />
      <Location />
    </MemoryRouter>,
  );
  expect(screen.queryByRole("status")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "taskEntryNew" })).toBeDisabled();
  const completed = {
    ...cloudRoom,
    messages: [
      ...cloudRoom.messages,
      { id: "reply", sender_id: "user-cloud", content: "Done", client_message_id: "relay-reply:job" },
    ],
  };
  rerender(
    <MemoryRouter>
      <TaskConversationControls conversation={completed} agents={[]} participants={[]} t={t} />
      <Location />
    </MemoryRouter>,
  );
  fireEvent.click(screen.getByRole("button", { name: "taskEntryNew" }));
  expect(screen.getByTestId("cloud-location")).toHaveTextContent("/new?cloud=agt_cloud");
});

it.each([false, true])("ignores legacy turn receipts and shows the autonomous pause state (%s)", (paused) => {
  render(
    <TaskConversationControls
      conversation={{
        ...conversation,
        is_direct: false,
        type: "autonomous",
        autonomous_state: { source_id: "m", paused, receipts: Array.from({ length: 16 }, (_, i) => String(i)) },
      }}
      agents={[agent]}
      participants={[]}
      t={t}
    />,
  );
  if (paused) {
    expect(screen.getByRole("status")).toHaveTextContent("autonomousPaused");
  } else {
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  }
});
