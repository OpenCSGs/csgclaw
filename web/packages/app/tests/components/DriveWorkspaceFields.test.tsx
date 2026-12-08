import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { DriveWorkspaceFields } from "@/pages/SettingsPage/sections/DriveWorkspaceFields";
import type { DriveWorkspace } from "@/api/driveWorkspace";
import { connectDrive, getDriveDefaults, listDriveDirectories } from "@/api/driveWorkspace";
vi.mock("@/api/driveWorkspace", () => ({
  connectDrive: vi.fn(),
  getDriveDefaults: vi.fn(),
  listDriveDirectories: vi.fn(),
}));
function Profile({ authenticated = true }: { authenticated?: boolean }) {
  const [value, change] = useState<DriveWorkspace>({ bucket: "", prefix: "", user_id: "" });
  const [point, setPoint] = useState("");
  return (
    <>
      <DriveWorkspaceFields
        value={value}
        point={point}
        locale="en"
        authenticated={authenticated}
        canPick={false}
        onChange={(next, path) => {
          change(next);
          setPoint(path);
        }}
      />
      <output aria-label="Saved options">{JSON.stringify({ ...value, mount_point: point })}</output>
    </>
  );
}
test("connects with the current account and selects a directory", async () => {
  const user = userEvent.setup();
  const listing = {
    workspace_name: "alice",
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
  expect(await screen.findByDisplayValue("https://iam.example.test")).toBeTruthy();
  await user.clear(screen.getByRole("textbox", { name: "Drive IAM address" }));
  await user.type(screen.getByRole("textbox", { name: "Drive IAM address" }), "https://custom.test");
  expect(listDriveDirectories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Connect drive" }));
  expect(connectDrive).toHaveBeenCalledWith("https://custom.test", expect.any(AbortSignal));
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).not.toContain("access_key");
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).toContain(listing.workspace_name);
  await user.click(await screen.findByRole("button", { name: "Browse directories" }));
  await user.click(await screen.findByRole("combobox", { name: "Choose a subdirectory" }));
  await user.click(await screen.findByRole("option", { name: "project" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Local mount point" }), { target: { value: "/mnt/agent" } });
  expect(screen.getByRole("status", { name: "Saved options" }).textContent).toContain('"prefix":"project"');
  expect(screen.queryByLabelText("Workspace Name")).toBeNull();
});

test("requires an OpenCSG login to connect", async () => {
  vi.clearAllMocks();
  vi.mocked(getDriveDefaults).mockResolvedValue({ address: "https://iam.example.test" });
  render(<Profile authenticated={false} />);
  expect(((await screen.findByRole("button", { name: "Connect drive" })) as HTMLButtonElement).disabled).toBe(true);
  expect(connectDrive).not.toHaveBeenCalled();
  expect(listDriveDirectories).not.toHaveBeenCalled();
});
