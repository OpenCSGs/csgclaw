import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { RuntimeOptionsFields } from "@/components/business/ProfileControls/RuntimeOptionsFields";
import { agentToDraft } from "@/models/agents";
import { connectDrive, getDriveDefaults, listDriveDirectories } from "@/api/driveWorkspace";
vi.mock("@/api/driveWorkspace", () => ({
  connectDrive: vi.fn(),
  getDriveDefaults: vi.fn(),
  listDriveDirectories: vi.fn(),
}));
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
  const listing = {
    workspace_name: "team-design",
    user_id: "alice",
    roots: [{ bucket: "team-design", prefix: "" }],
    children: ["project"],
    platform: "darwin",
  };
  vi.mocked(connectDrive).mockResolvedValue(listing);
  vi.mocked(listDriveDirectories).mockResolvedValue(listing);
  vi.mocked(getDriveDefaults).mockResolvedValue({ address: "https://iam.example.test" });
  render(<Profile />);
  expect(listDriveDirectories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "OpenCSG Drive" }));
  expect(await screen.findByDisplayValue("https://iam.example.test")).toBeTruthy();
  await user.clear(screen.getByRole("textbox", { name: "Drive IAM address" }));
  await user.type(screen.getByRole("textbox", { name: "Drive IAM address" }), "https://custom.test");
  await user.type(screen.getByLabelText("Workspace Name"), "team-design");
  expect(listDriveDirectories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Connect workspace" }));
  expect(connectDrive).toHaveBeenCalledWith("https://custom.test", "team-design", expect.any(AbortSignal));
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).not.toContain("access_key");
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).toContain(listing.workspace_name);
  expect((screen.getByLabelText("Workspace Name") as HTMLInputElement).value).toBe("team-design");
  await user.click(await screen.findByRole("button", { name: "Browse directories" }));
  await user.click(await screen.findByRole("combobox", { name: "Choose a subdirectory" }));
  await user.click(await screen.findByRole("option", { name: "project" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Local mount point" }), { target: { value: "/mnt/agent" } });
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).toContain('"prefix":"project"');
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "Local directory" }));
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).not.toContain("drive_workspace");
});

test("disables the workspace name when signed out", async () => {
  vi.clearAllMocks();
  vi.mocked(getDriveDefaults).mockResolvedValue({ address: "https://iam.example.test" });
  const user = userEvent.setup();
  render(<Profile authenticated={false} />);
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "OpenCSG Drive" }));
  expect(await screen.findByDisplayValue("https://iam.example.test")).toBeTruthy();
  expect((screen.getByLabelText("Workspace Name") as HTMLInputElement).disabled).toBe(true);
  expect((screen.getByRole("button", { name: "Connect workspace" }) as HTMLButtonElement).disabled).toBe(true);
  expect(listDriveDirectories).not.toHaveBeenCalled();
  expect(connectDrive).not.toHaveBeenCalled();
});
