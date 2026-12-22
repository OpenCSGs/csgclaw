import { existsSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { X } from "lucide-react";
import * as ui from "@/components/ui";
import {
  Button,
  IconButton,
  LinkButton,
  Switch,
  Field,
  TextInput,
  TextArea,
  Select,
  Combobox,
  DialogRoot,
  DialogTrigger,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogCloseButton,
  DialogBody,
  DialogFooter,
  StatusBadge,
  InlineError,
  EmptyState,
} from "@/components/ui";

const guides = ["../../DESIGN.md", "../../DESIGN.zh.md"].map((path) => readFileSync(path, "utf8"));

test("developer and agent entrypoints reach the guides and their references resolve", () => {
  expect(readFileSync("../../../AGENTS.md", "utf8")).toContain("](web/DESIGN.md)");
  const index = readFileSync("../../../docs/tech/web/README.md", "utf8");
  for (const name of ["DESIGN.md", "DESIGN.zh.md"]) expect(index).toContain("](../../../web/" + name + ")");
  for (const guide of guides) {
    for (const [, target] of guide.matchAll(/\]\(([^)]+)\)/g)) {
      expect(existsSync(resolve("../..", target)), target).toBe(true);
    }
  }
});

function tableSymbols(guide: string) {
  const rows = guide
    .split("\n")
    .filter((line) => line.startsWith("|"))
    .join("\n");
  return Array.from(rows.matchAll(/\x60([A-Z]\w+|--[\w-]+)\x60/g), (match) => match[1]);
}

test("both design guides name the same public controls and existing theme roles", () => {
  const symbols = tableSymbols(guides[0]);
  expect(symbols).toEqual(tableSymbols(guides[1]));
  expect(symbols).toEqual(
    expect.arrayContaining(["IconButton", "Switch", "DialogCloseButton", "--muted", "--csgclaw-ui-muted"]),
  );
  const app = readFileSync("src/shared/styles/tokens.css", "utf8");
  const theme = readFileSync("../csgclaw-ui/src/theme.css", "utf8");
  const references = guides.flatMap((guide) =>
    Array.from(guide.matchAll(/\x60(--[a-z][\w-]*)\x60/g), (match) => match[1]),
  );
  for (const symbol of new Set([...symbols, ...references])) {
    if (symbol.startsWith("--")) {
      const source = symbol.startsWith("--csgclaw-ui-") ? theme : app;
      expect(source).toMatch(new RegExp("^\\s*" + symbol + "\\s*:", "m"));
    } else expect(ui).toHaveProperty(symbol);
  }
});

// Example strings stand in for localized labels supplied by the calling page.
test("commands, navigation and a compact setting retain their distinct behavior", async () => {
  const user = userEvent.setup();
  const onToggle = vi.fn();
  render(
    <>
      <Button variant="primary" loading>
        Save
      </Button>
      <IconButton icon={<X />} label="Dismiss notice" />
      <LinkButton href="#/agents">Agents</LinkButton>
      <Switch size="sm" aria-label="Notifications" checked={false} onCheckedChange={onToggle} />
    </>,
  );
  expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Dismiss notice" })).toBeEnabled();
  expect(screen.getByRole("link", { name: "Agents" })).toHaveAttribute("href", "#/agents");
  await user.click(screen.getByRole("switch", { name: "Notifications" }));
  expect(onToggle).toHaveBeenCalledWith(true);
});

test("labels and feedback remain available in a form", () => {
  const options = [{ label: "Team", value: "team" }];
  render(
    <>
      <Field label="Name" error="Enter a name">
        <TextInput size="sm" />
      </Field>
      <Field label="Description">
        <TextArea />
      </Field>
      <Field label="Visibility">
        <Select options={options} />
      </Field>
      <Field label="Owner">
        <Combobox options={options} searchPlaceholder="Search owners" emptyLabel="No owners" />
      </Field>
      <StatusBadge tone="positive">Available</StatusBadge>
      <InlineError>Save failed. Try again.</InlineError>
      <EmptyState title="No results" description="Change your filters." />
    </>,
  );
  expect(screen.getByRole("textbox", { name: "Name" })).toHaveAccessibleDescription("Enter a name");
  expect(screen.getByRole("textbox", { name: "Description" })).toBeVisible();
  expect(screen.getByLabelText("Visibility")).toBeVisible();
  expect(screen.getByLabelText("Owner")).toBeVisible();
  expect(screen.getByText("Available")).toBeVisible();
  expect(screen.getByText("Save failed. Try again.")).toBeVisible();
  expect(screen.getByText("No results")).toBeVisible();
});

test("a named dialog returns focus to its trigger after Escape", async () => {
  const user = userEvent.setup();
  render(
    <DialogRoot>
      <DialogTrigger asChild>
        <Button>Edit</Button>
      </DialogTrigger>
      <DialogContent scrollBody>
        <DialogHeader>
          <DialogTitle>Edit agent</DialogTitle>
          <DialogCloseButton label="Close" />
        </DialogHeader>
        <DialogBody>
          <DialogDescription>Choose a display name.</DialogDescription>
        </DialogBody>
        <DialogFooter>
          <Button variant="primary">Save</Button>
        </DialogFooter>
      </DialogContent>
    </DialogRoot>,
  );
  const trigger = screen.getByRole("button", { name: "Edit" });
  await user.click(trigger);
  expect(await screen.findByRole("dialog", { name: "Edit agent" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Close" })).toBeEnabled();
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).toBeNull();
  await vi.waitFor(() => expect(trigger).toHaveFocus());
});
