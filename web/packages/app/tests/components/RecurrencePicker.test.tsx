import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ScheduledTaskRecurrence } from "@/models/scheduledTasks";
import { RecurrencePicker } from "@/pages/TasksPage/components/TasksView/ScheduleControls/RecurrencePicker";
import { createTranslator } from "@/shared/i18n";

function TestPicker() {
  const [value, setValue] = useState<ScheduledTaskRecurrence>("daily");

  return (
    <RecurrencePicker
      value={value}
      summary={value}
      weekdays={[3]}
      monthDays={[]}
      t={createTranslator("zh")}
      onChangeType={setValue}
      onToggleWeekday={vi.fn()}
      onToggleMonthDay={vi.fn()}
    />
  );
}

it("highlights only the recurrence whose weekday panel is open", async () => {
  const user = userEvent.setup();
  const { baseElement } = render(<TestPicker />);
  await user.click(screen.getByRole("button", { name: "计划" }));

  const weekly = screen.getByRole("option", { name: "每周" });
  const biweekly = screen.getByRole("option", { name: "每两周" });
  const weeklyCaret = screen.getByRole("button", { name: "每周" });
  const biweeklyCaret = screen.getByRole("button", { name: "每两周" });

  await user.click(weekly);
  expect(baseElement.querySelectorAll('[data-flyout="true"]')).toHaveLength(1);
  expect(weeklyCaret).toHaveAttribute("aria-expanded", "true");
  expect(biweeklyCaret).toHaveAttribute("aria-expanded", "false");

  await user.click(biweeklyCaret);
  expect(baseElement.querySelectorAll('[data-flyout="true"]')).toHaveLength(1);
  expect(weeklyCaret).toHaveAttribute("aria-expanded", "false");
  expect(biweeklyCaret).toHaveAttribute("aria-expanded", "true");
  expect(biweekly).toHaveAttribute("aria-selected", "true");
  expect(screen.getByRole("option", { name: "周三" })).toHaveAttribute("aria-selected", "true");

  await user.click(biweeklyCaret);
  expect(baseElement.querySelectorAll('[data-flyout="true"]')).toHaveLength(0);
  expect(biweekly).toHaveAttribute("aria-selected", "true");
});
