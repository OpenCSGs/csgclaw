import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  Button,
  EmptyState,
  MediaGeneration,
  QuestionCard,
  SegmentedControl,
  Select,
  StatusBadge,
} from "@/components/ui";

test("keyboard navigation skips unavailable segments and commits one enabled choice", async () => {
  const user = userEvent.setup();
  const change = vi.fn();
  render(
    <SegmentedControl
      label="View"
      value="list"
      options={[
        { value: "list", label: "List" },
        { value: "gallery", label: "Gallery", disabled: true },
        { value: "grid", label: "Grid" },
      ]}
      onChange={change}
    />,
  );
  await user.tab();
  expect(screen.getByRole("radio", { name: "List" })).toHaveFocus();
  await user.keyboard("{ArrowRight}");
  await vi.waitFor(() => expect(screen.getByRole("radio", { name: "Grid" })).toHaveFocus());
  await user.keyboard("{Enter}");
  expect(change).toHaveBeenCalledExactlyOnceWith("grid");
});

test("question cards expose the selected answer and dispatch the next choice by keyboard", async () => {
  const user = userEvent.setup();
  const answer = vi.fn();
  render(
    <QuestionCard
      title="Report"
      selection={{ questionId: "view", optionIndex: 0 }}
      questions={[{ id: "view", prompt: "Format?", options: [{ label: "Summary" }, { label: "Details" }] }]}
      labels={{
        answer: "Answer",
        navigation: "Questions",
        previous: "Previous",
        next: "Next",
        progress: (n, total) => n + "/" + total,
      }}
      onAnswer={answer}
    />,
  );
  expect(screen.getByRole("button", { name: "Summary", pressed: true })).toBeVisible();
  screen.getByRole("button", { name: "Details", pressed: false }).focus();
  await user.keyboard("{Enter}");
  expect(answer).toHaveBeenCalledExactlyOnceWith("view", 1);
});

test("media generation reports progress and replaces it with failure details and retry", async () => {
  const retry = vi.fn();
  const user = userEvent.setup();
  const view = render(<MediaGeneration kind="image" state="pending" label="Generating" progress={42} />);
  expect(screen.getByRole("status")).toHaveTextContent("Generating");
  expect(screen.getByRole("progressbar", { name: "Generating" })).toHaveAttribute("aria-valuenow", "42");
  view.rerender(
    <MediaGeneration
      kind="image"
      state="failed"
      label="Failed"
      failureMessage="Request timed out"
      actions={<Button onClick={retry}>Retry</Button>}
    />,
  );
  expect(screen.queryByRole("progressbar")).not.toBeInTheDocument();
  expect(screen.getByRole("status")).toHaveTextContent("Failed");
  expect(screen.getByText("Request timed out")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Retry" }));
  expect(retry).toHaveBeenCalledOnce();
});

test("status text remains visible and the empty-state action is keyboard accessible", async () => {
  const user = userEvent.setup();
  const add = vi.fn();
  render(
    <>
      <StatusBadge tone="warning">Offline</StatusBadge>
      <EmptyState title="No files" actions={<Button onClick={add}>Add file</Button>} />
    </>,
  );
  expect(screen.getByText("Offline")).toBeVisible();
  await user.tab();
  await user.keyboard("{Enter}");
  expect(add).toHaveBeenCalledOnce();
});

test("select releases the background on Escape and restores the trigger without changing the selection", async () => {
  const user = userEvent.setup();
  const change = vi.fn();
  const { container } = render(
    <Select
      value="one"
      options={[
        { value: "one", label: "One" },
        { value: "two", label: "Two" },
      ]}
      onValueChange={change}
    />,
  );
  const trigger = screen.getByRole("combobox");
  trigger.focus();
  await user.keyboard("{ArrowDown}");
  expect(await screen.findByRole("listbox")).toBeVisible();
  await waitFor(() => expect(container.inert).toBe(true));
  await user.keyboard("{Escape}");
  await waitFor(() => expect(trigger).toHaveFocus());
  expect(container.inert).toBe(false);
  expect(change).not.toHaveBeenCalled();
});
