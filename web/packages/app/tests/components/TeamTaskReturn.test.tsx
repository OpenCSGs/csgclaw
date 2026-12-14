import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router-dom";
import { useWorkspaceNavigation } from "@/hooks/workspace/useWorkspaceNavigation";
import { TasksPage } from "@/pages/TasksPage";

const { closeTaskDetails } = vi.hoisted(() => ({ closeTaskDetails: vi.fn() }));

vi.mock("@/hooks/workspace", () => ({
  useWorkspaceControllerContext: () => ({
    ready: true,
    taskViewProps: { onCloseTaskDetails: closeTaskDetails },
  }),
}));

vi.mock("@/pages/TasksPage/useScheduledTaskConversation", () => ({
  useScheduledTaskConversation: () => ({}),
}));

vi.mock("@/pages/TasksPage/components", () => ({
  TasksView: ({ onCloseTaskDetails }: { onCloseTaskDetails: () => void }) => (
    <button onClick={onCloseTaskDetails}>Close task</button>
  ),
}));

function Team() {
  const location = useLocation();
  const navigation = useWorkspaceNavigation({
    dataReady: true,
    location,
    navigate: useNavigate(),
    setActiveConversationId: vi.fn(),
    rooms: [],
  });

  return (
    <button onClick={() => navigation.selectTasks("task-1", { state: { fromTeamTaskList: true } })}>
      Open task {location.pathname + location.search}
    </button>
  );
}

describe("team task detail navigation", () => {
  beforeEach(() => closeTaskDetails.mockClear());

  it("returns to the same team route and query when the task closes", () => {
    render(
      <MemoryRouter initialEntries={["/teams/team-1?filter=teams&team_tab=records"]}>
        <Routes>
          <Route path="/teams/:id" element={<Team />} />
          <Route path="/tasks/:id" element={<TasksPage />} />
        </Routes>
      </MemoryRouter>,
    );

    const entry = "Open task /teams/team-1?filter=teams&team_tab=records";
    fireEvent.click(screen.getByRole("button", { name: entry }));
    fireEvent.click(screen.getByRole("button", { name: "Close task" }));
    expect(screen.getByRole("button", { name: entry })).toBeInTheDocument();
    expect(closeTaskDetails).not.toHaveBeenCalled();
  });

  it("uses the default close action for a direct task link", () => {
    render(
      <MemoryRouter initialEntries={["/tasks/task-1"]}>
        <TasksPage />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Close task" }));
    expect(closeTaskDetails).toHaveBeenCalledOnce();
  });
});
