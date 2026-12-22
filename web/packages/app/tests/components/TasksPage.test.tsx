import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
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

it("uses the default close action for a direct task link", () => {
  render(
    <MemoryRouter initialEntries={["/tasks/task-1"]}>
      <TasksPage />
    </MemoryRouter>,
  );

  fireEvent.click(screen.getByRole("button", { name: "Close task" }));
  expect(closeTaskDetails).toHaveBeenCalledOnce();
});
