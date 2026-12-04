import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { RuntimeOptionsFields } from "@/components/business/ProfileControls/RuntimeOptionsFields";
import { agentToDraft } from "@/models/agents";
import { listDriveDirectories } from "@/api/driveWorkspace";
vi.mock("@/api/driveWorkspace", () => ({ listDriveDirectories: vi.fn() }));
function Profile() {
  const [draft, change] = useState(agentToDraft({ name: "Worker", runtime_kind: "codex" }));
  return (
    <>
      <RuntimeOptionsFields
        locale="en"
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
  render(<Profile />);
  expect(listDriveDirectories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("combobox", { name: "Workspace source" }));
  await user.click(screen.getByRole("option", { name: "OpenCSG Drive" }));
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
