import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { RuntimeOptionsFields } from "@/components/business/ProfileControls/RuntimeOptionsFields";
import { agentToDraft } from "@/models/agents";
import { getDriveDefaults, listDriveDirectories } from "@/api/driveWorkspace";
vi.mock("@/api/driveWorkspace", () => ({ getDriveDefaults: vi.fn(), listDriveDirectories: vi.fn() }));
function Profile({ authenticated = true }: { authenticated?: boolean }) {
  const [draft, change] = useState(agentToDraft({ name: "Worker", runtime_kind: "codex" }));
  return (
    <>
      <RuntimeOptionsFields
        locale="en"
        authenticated={authenticated}
        draft={draft}
        onDraftChange={change}
        schemas={[{ path: "local_workspace_dir", type: "directory", label: "Local directory" }]}
      />
      <output aria-label="Saved options">{JSON.stringify(draft.runtime_options)}</output>
    </>
  );
}
test("selects a Drive directory and restores local workspace editing", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveDirectories).mockResolvedValue({
    user_id: "alice",
    roots: [{ bucket: "alice", prefix: "" }],
    children: ["project"],
    platform: "darwin",
  });
  vi.mocked(getDriveDefaults).mockResolvedValue({ address: "https://iam.example.test" });
  render(<Profile />);
  expect(listDriveDirectories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "OpenCSG Drive" }));
  expect(await screen.findByDisplayValue("https://iam.example.test")).toBeTruthy();
  await user.clear(screen.getByRole("textbox", { name: "Drive IAM address" }));
  await user.type(screen.getByRole("textbox", { name: "Drive IAM address" }), "https://custom.test");
  await user.type(screen.getByRole("textbox", { name: "Drive username" }), "alice");
  expect(listDriveDirectories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Load buckets" }));
  expect(listDriveDirectories).toHaveBeenCalledWith(
    { address: "https://custom.test", user_id: "alice", bucket: "", prefix: "" },
    expect.any(AbortSignal),
  );
  await user.click(await screen.findByRole("combobox", { name: "Bucket or shared directory" }));
  await user.click(await screen.findByRole("option", { name: "alice/" }));
  await user.click(await screen.findByRole("combobox", { name: "Choose a subdirectory" }));
  await user.click(await screen.findByRole("option", { name: "project" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Local mount point" }), { target: { value: "/mnt/agent" } });
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).toContain('"prefix":"project"');
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "Local directory" }));
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).not.toContain("drive_workspace");
});

test("disables the Drive username when signed out", async () => {
  vi.clearAllMocks();
  vi.mocked(getDriveDefaults).mockResolvedValue({ address: "https://iam.example.test" });
  const user = userEvent.setup();
  render(<Profile authenticated={false} />);
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "OpenCSG Drive" }));
  expect(await screen.findByDisplayValue("https://iam.example.test")).toBeTruthy();
  expect((screen.getByRole("textbox", { name: "Drive username" }) as HTMLInputElement).disabled).toBe(true);
  expect((screen.getByRole("button", { name: "Load buckets" }) as HTMLButtonElement).disabled).toBe(true);
  expect(listDriveDirectories).not.toHaveBeenCalled();
});
