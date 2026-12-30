import { useState } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Combobox, DialogContent, DialogRoot, DialogTitle, Field, TooltipProvider } from "csgclaw-ui";
import selectionStyles from "csgclaw-ui/testing/Select/Select.module.css";

const options = [
  { value: "alpha", label: "Alpha" },
  { value: "disabled", label: "Disabled", disabled: true },
  { value: "beta", label: "Beta" },
];

test.each(["sm", "md"] as const)("size %s retains the local trigger sizing", (size) => {
  render(<Combobox size={size} options={options} searchPlaceholder="Find" />);
  expect(screen.getByRole("combobox")).toHaveClass(selectionStyles[`csg-select-trigger-${size}`]);
});

function Harness({ onChange = () => {} }: { onChange?: (value: string) => void }) {
  const [value, setValue] = useState("alpha");
  return (
    <>
      <Field label="Model" hint="Choose a model" error="Check this value">
        <Combobox
          value={value}
          options={options}
          searchPlaceholder="Search models"
          emptyLabel="No matches"
          onValueChange={(next) => {
            setValue(next);
            onChange(next);
          }}
        />
      </Field>
      <button>Next field</button>
    </>
  );
}

test("search, keyboard selection and focus restoration work without selecting disabled options", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  render(<Harness onChange={changed} />);
  const trigger = screen.getByRole("combobox", { name: "Model" });
  expect(trigger).toHaveAttribute("aria-invalid", "true");
  expect(trigger).toHaveAccessibleDescription("Choose a model Check this value");
  await user.click(trigger);
  const input = screen.getByRole("combobox", { name: "Search models" });
  expect(input).toHaveFocus();
  expect(trigger.tabIndex).toBe(-1);
  await user.keyboard("{ArrowDown}{Enter}");
  expect(changed).toHaveBeenCalledWith("beta");
  await waitFor(() => expect(trigger).toHaveFocus());
  expect(trigger.tabIndex).toBe(0);
  expect(trigger).toHaveTextContent("Beta");
  await user.click(trigger);
  await user.type(screen.getByRole("combobox", { name: "Search models" }), "absent");
  expect(screen.getByRole("status")).toHaveTextContent("No matches");
  await user.keyboard("{Enter}");
  expect(changed).toHaveBeenCalledTimes(1);
  await user.keyboard("{Escape}");
  expect(trigger).toHaveTextContent("Beta");
});

test("action options are disabled in the native form select", () => {
  const { container } = render(
    <Combobox
      name="model"
      options={[...options, { value: "__retry__", label: "Retry", action: true }]}
      searchPlaceholder="Find"
    />,
  );
  const select = container.querySelector('select[name="model"]');
  expect(select).not.toBeNull();
  const retry = select?.querySelector('option[value="__retry__"]') as HTMLOptionElement | null;
  expect(retry).not.toBeNull();
  expect(retry?.disabled).toBe(true);
});

test("IME confirmation does not select an option and Tab leaves the picker", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  render(<Harness onChange={changed} />);
  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const input = screen.getByRole("combobox", { name: "Search models" });
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter", keyCode: 229, isComposing: true });
  expect(changed).not.toHaveBeenCalled();
  fireEvent.compositionEnd(input);
  await user.tab();
  await waitFor(() => expect(screen.getByRole("button", { name: "Next field" })).toHaveFocus());
  expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
});

test("Escape dismisses the picker while leaving its containing dialog open", async () => {
  const user = userEvent.setup();
  const closed = vi.fn();
  render(
    <DialogRoot defaultOpen onOpenChange={closed}>
      <DialogContent aria-describedby={undefined}>
        <DialogTitle>Configure</DialogTitle>
        <Harness />
      </DialogContent>
    </DialogRoot>,
  );
  await user.click(screen.getByRole("combobox", { name: "Model" }));
  await user.keyboard("{Escape}");
  expect(screen.getByRole("dialog", { name: "Configure" })).toBeInTheDocument();
  expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
  expect(closed).not.toHaveBeenCalled();
});

test("business empty values submit as empty and unavailable saved values remain visible", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  const view = render(
    <form aria-label="Configuration">
      <Combobox
        name="model"
        defaultValue="old"
        options={[
          { value: "", label: "None" },
          { value: "old", label: "Saved model", disabled: true },
        ]}
        searchPlaceholder="Find"
        onValueChange={changed}
      />
    </form>,
  );
  const trigger = screen.getByRole("combobox");
  expect(trigger).toHaveTextContent("Saved model");
  await user.click(trigger);
  await user.click(screen.getByRole("option", { name: "Saved model" }));
  expect(changed).not.toHaveBeenCalled();
  await user.click(screen.getByRole("option", { name: "None" }));
  expect(changed).toHaveBeenCalledWith("");
  expect(new FormData(view.container.querySelector("form")!).get("model")).toBe("");
});

test("a disabled picker cannot be opened", async () => {
  const user = userEvent.setup();
  render(<Combobox disabled value="alpha" options={options} searchPlaceholder="Find" />);
  await user.click(screen.getByRole("combobox"));
  expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
});

test("group separators and long labels preserve keyboard selection and search", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  const longLabel = "provider/model_with_a_long_unbroken_identifier_".repeat(4);
  render(
    <Combobox
      defaultValue="auto"
      options={[
        { value: "auto", label: "Auto", separatorAfter: true },
        { value: "disabled", label: "Disabled model", disabled: true },
        { value: "long", label: longLabel, description: "Provider model" },
      ]}
      searchPlaceholder="Find model"
      onValueChange={changed}
    />,
  );
  const trigger = screen.getByRole("combobox");
  await user.click(trigger);
  expect(screen.getByRole("separator")).toBeInTheDocument();
  expect(screen.getByRole("option", { name: (name) => name.startsWith(longLabel) })).toHaveTextContent(
    "Provider model",
  );
  await user.keyboard("{ArrowDown}{Enter}");
  expect(changed).toHaveBeenCalledWith("long");
  await waitFor(() => expect(trigger).toHaveFocus());
  await user.click(trigger);
  await user.type(screen.getByRole("combobox", { name: "Find model" }), "unbroken_identifier");
  expect(screen.getAllByRole("option")).toHaveLength(1);
  expect(screen.queryByRole("separator")).not.toBeInTheDocument();
  expect(screen.getByRole("option")).toHaveAttribute("aria-selected", "true");
});

test("group headings stay non-selectable while keyboard navigation crosses groups", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  render(
    <Combobox
      options={[
        { value: "auto", label: "Follow agent" },
        { value: "qwen", label: "Qwen", group: "OpenCSG" },
        { value: "claude", label: "Claude", group: "Claude Code" },
      ]}
      searchPlaceholder="Find model"
      onValueChange={changed}
    />,
  );
  await user.click(screen.getByRole("combobox"));
  expect(screen.getAllByRole("option")).toHaveLength(3);
  expect(screen.getByRole("option", { name: "Qwen" })).toHaveClass(selectionStyles["csg-select-item"]);
  expect(screen.getByRole("group", { name: "OpenCSG" })).toContainElement(screen.getByRole("option", { name: "Qwen" }));
  expect(screen.getByRole("group", { name: "Claude Code" })).toContainElement(
    screen.getByRole("option", { name: "Claude" }),
  );
  await user.keyboard("{ArrowDown}{ArrowDown}{Enter}");
  expect(changed).toHaveBeenCalledWith("claude");
});

test("Tab and Shift+Tab leave a portalled picker and skip hidden fields in its dialog", async () => {
  const user = userEvent.setup();
  render(
    <DialogRoot defaultOpen>
      <DialogContent aria-describedby={undefined}>
        <DialogTitle>Configure</DialogTitle>
        <button>Previous field</button>
        <div style={{ display: "none" }}>
          <button>Hidden previous field</button>
        </div>
        <Combobox triggerProps={{ "aria-label": "Model" }} options={options} searchPlaceholder="Search models" />
        <div style={{ display: "none" }}>
          <button>Hidden next field</button>
        </div>
        <button>Next field</button>
      </DialogContent>
    </DialogRoot>,
  );
  const trigger = screen.getByRole("combobox", { name: "Model" });
  await user.click(trigger);
  expect(screen.getByRole("listbox").closest('[role="dialog"]')).toBeNull();
  await user.tab();
  await waitFor(() => expect(screen.getByRole("button", { name: "Next field" })).toHaveFocus());
  await user.click(trigger);
  await user.tab({ shift: true });
  await waitFor(() => expect(screen.getByRole("button", { name: "Previous field" })).toHaveFocus());
  expect(screen.getByRole("dialog", { name: "Configure" })).toBeInTheDocument();
});

test("Tab reaches footer actions before leaving a portalled picker", async () => {
  const user = userEvent.setup();
  render(
    <DialogRoot defaultOpen>
      <DialogContent aria-describedby={undefined}>
        <DialogTitle>Configure</DialogTitle>
        <Combobox
          triggerProps={{ "aria-label": "Model" }}
          options={options}
          searchPlaceholder="Search models"
          tabIntoFooter
          footer={
            <>
              <button disabled>Unavailable action</button>
              <button>Add provider</button>
              <button>Retry connection</button>
            </>
          }
        />
        <button>Next field</button>
      </DialogContent>
    </DialogRoot>,
  );

  await user.click(screen.getByRole("combobox", { name: "Model" }));
  const search = screen.getByRole("combobox", { name: "Search models" });
  await user.tab();
  expect(screen.getByRole("button", { name: "Add provider" })).toHaveFocus();
  await user.tab({ shift: true });
  expect(search).toHaveFocus();
  await user.tab();
  await user.tab();
  expect(screen.getByRole("button", { name: "Retry connection" })).toHaveFocus();
  await user.tab();
  await waitFor(() => expect(screen.getByRole("button", { name: "Next field" })).toHaveFocus());
  expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
});

test.each([false, true])("Tab keeps focus on the only footer action with no options (dialog: %s)", async (inDialog) => {
  const user = userEvent.setup();
  const onAdd = vi.fn();
  const picker = (
    <Combobox
      triggerProps={{ "aria-label": "Model" }}
      options={[]}
      searchPlaceholder="Search models"
      tabIntoFooter
      footer={<button onClick={onAdd}>Connect model service</button>}
    />
  );
  render(
    inDialog ? (
      <DialogRoot defaultOpen>
        <DialogContent aria-describedby={undefined}>
          <DialogTitle>Configure</DialogTitle>
          {picker}
        </DialogContent>
      </DialogRoot>
    ) : (
      picker
    ),
  );

  screen.getByRole("combobox", { name: "Model" }).focus();
  await user.keyboard("{Enter}");
  expect(screen.getByRole("combobox", { name: "Search models" })).toHaveFocus();
  await user.tab();
  expect(screen.getByRole("button", { name: "Connect model service" })).toHaveFocus();
  await user.keyboard("{Enter}");
  expect(onAdd).toHaveBeenCalledTimes(1);
});

test("a controlled saved value stays visible while async options load and then becomes selectable", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  const props = { value: "old", searchPlaceholder: "Find", onValueChange: changed };
  const view = render(<Combobox {...props} options={[]} loading loadingLabel="Loading models" />);
  const trigger = screen.getByRole("combobox");
  expect(trigger).toHaveTextContent("old");
  await user.click(trigger);
  expect(screen.getByRole("status")).toHaveTextContent("Loading models");
  await user.keyboard("{Enter}");
  expect(changed).not.toHaveBeenCalled();
  view.rerender(<Combobox {...props} options={[{ value: "old", label: "Saved model" }, ...options]} />);
  await user.type(screen.getByRole("combobox", { name: "Find" }), "beta");
  await user.keyboard("{Enter}");
  expect(changed).toHaveBeenCalledWith("beta");
  expect(trigger).toHaveTextContent("Saved model");
});

test("shows an option tooltip on hover and keyboard highlight without changing its label", async () => {
  const user = userEvent.setup();
  render(
    <TooltipProvider delayDuration={0}>
      <Combobox
        options={[
          { value: "alpha", label: "Alpha" },
          { value: "beta", label: "Beta", tooltip: "Balances cost and capability" },
        ]}
        defaultValue="alpha"
        searchPlaceholder="Find a model"
      />
    </TooltipProvider>,
  );

  const trigger = screen.getByRole("combobox");
  await user.click(trigger);
  const beta = screen.getByRole("option", { name: "Beta" });
  expect(beta).toHaveAccessibleDescription("Balances cost and capability");
  expect(beta).toHaveTextContent(/^Beta$/);
  await user.hover(beta);
  expect(await screen.findByRole("tooltip")).toHaveTextContent("Balances cost and capability");
  await user.unhover(beta);
  await user.keyboard("{ArrowUp}{ArrowDown}");
  expect(await screen.findByRole("tooltip")).toHaveTextContent("Balances cost and capability");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});
