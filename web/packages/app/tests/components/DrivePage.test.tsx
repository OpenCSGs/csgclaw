import { fireEvent, render, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { listDriveFiles, openDriveEntry, readDriveContent, uploadDriveFile } from "@/api/driveFiles";
import { getPersonalDrive } from "@/api/driveWorkspace";
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import { emptyAuthStatus } from "@/models/auth";
import DrivePage from "@/pages/DrivePage/DrivePage";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../helpers/queryClient";

vi.mock("@/api/driveFiles");
vi.mock("@/api/driveWorkspace");

const drive = { id: "personal-alice", user_id: "alice", mount_point: "/mnt/alice", can_open_locally: true };

function renderDrive() {
  vi.mocked(getPersonalDrive).mockResolvedValue(drive);
  const t = createTranslator("en");
  const controller = {
    t,
    sidebarProps: {
      t,
      locale: "en",
      authStatus: { ...emptyAuthStatus(), authenticated: true, user_id: drive.user_id },
    },
  } as WorkspaceController;
  return render(
    <MemoryRouter initialEntries={["/drive"]}>
      <WorkspaceControllerProvider controller={controller}>
        <DrivePage />
      </WorkspaceControllerProvider>
    </MemoryRouter>,
    { wrapper: createQueryWrapper().wrapper },
  );
}

test("lists project folders in the sidebar and returns to the root through the breadcrumb", async () => {
  const user = userEvent.setup();
  const project = { name: "Design", path: "Design", isDir: true, size: 0, modTime: "", mimeType: "inode/directory" };
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path === "" ? [project] : []));
  renderDrive();

  const sidebar = within(await screen.findByRole("complementary", { name: "All projects" }));
  const folder = await sidebar.findByRole("button", { name: project.name });
  expect(sidebar.getAllByRole("button")).toEqual([sidebar.getByRole("button", { name: "New project" }), folder]);
  await user.click(folder);
  expect(folder).toHaveAttribute("aria-current", "page");
  const breadcrumb = within(screen.getByRole("navigation", { name: "Drive location" }));
  await user.click(breadcrumb.getByRole("button", { name: "All projects" }));
  expect(within(screen.getByRole("table")).getByRole("button", { name: project.name })).toBeVisible();
});

test("refreshes the file list from the Sync button", async () => {
  const user = userEvent.setup();
  const file = { name: "notes.md", path: "notes.md", isDir: false, size: 24, modTime: "", mimeType: "text/markdown" };
  vi.mocked(listDriveFiles).mockResolvedValue([file]);
  renderDrive();
  await screen.findByText(file.name);

  vi.mocked(listDriveFiles).mockResolvedValue([{ ...file, name: "updated.md", path: "updated.md" }]);
  await user.click(screen.getByRole("button", { name: "Sync" }));
  expect(await screen.findByText("updated.md")).toBeVisible();
  expect(screen.getByRole("button", { name: "Sync" })).toHaveTextContent("Sync");
});

test("offers download and reveal in the file manager as explicit actions on a drive file", async () => {
  const user = userEvent.setup();
  const name = "notes.md";
  vi.mocked(listDriveFiles).mockResolvedValue([
    { name, path: name, isDir: false, size: 24, modTime: "2026-12-01T09:00:00Z", mimeType: "text/markdown" },
  ]);
  renderDrive();

  const filename = await screen.findByText(name);
  await user.click(filename);
  await user.dblClick(filename);
  expect(readDriveContent).not.toHaveBeenCalled();
  expect(openDriveEntry).not.toHaveBeenCalled();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(screen.queryByRole("complementary", { name: "Attachment preview" })).not.toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: `More actions for ${name}` }));
  const menu = within(screen.getByRole("menu"));
  expect(menu.getByRole("menuitem", { name: "Download" })).toBeVisible();
  fireEvent.keyDown(menu.getByRole("menuitem", { name: "Open locally" }), { key: "ArrowRight" });
  await user.click(await screen.findByRole("menuitem", { name: "Open containing folder" }));
  expect(openDriveEntry).toHaveBeenCalledWith(drive.id, name);
  expect(readDriveContent).not.toHaveBeenCalled();
});

test("shows availability for an unsupported login environment without accessing files", async () => {
  vi.mocked(getPersonalDrive).mockRejectedValueOnce({ code: "drive_service_unavailable" });
  vi.mocked(listDriveFiles).mockClear();
  renderDrive();
  expect(await screen.findByRole("alert")).toHaveTextContent("Drive is not available in this environment yet.");
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  expect(listDriveFiles).not.toHaveBeenCalled();
});

test("resumes a folder upload at the failed file in its original directory", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([
    { name: "Project", path: "Project", isDir: true, size: 0, modTime: "", mimeType: "" },
  ]);
  const upload = vi.mocked(uploadDriveFile).mockReset().mockResolvedValue(undefined);
  upload
    .mockResolvedValueOnce(undefined)
    .mockRejectedValueOnce(new Error("interrupted"))
    .mockRejectedValueOnce({ code: "drive_file_exists" });
  const { container } = renderDrive();
  const nav = within(await screen.findByRole("complementary", { name: "All projects" }));
  await user.click(await nav.findByRole("button", { name: "Project" }));
  const files = ["a", "b", "c"].map((name) => {
    const file = new File([name], name);
    Object.defineProperty(file, "webkitRelativePath", { value: "folder/" + name });
    return file;
  });
  fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
  expect(await screen.findByRole("alert")).toHaveTextContent("folder/b");
  expect(screen.queryByRole("button", { name: "Skip this file" })).toBeNull();
  await user.click(
    within(screen.getByRole("navigation", { name: "Drive location" })).getByRole("button", { name: "All projects" }),
  );
  await user.click(screen.getByRole("button", { name: "Retry" }));
  await user.click(await screen.findByRole("button", { name: "Skip this file" }));
  await waitFor(() =>
    expect(upload.mock.calls.map(([, path]) => path)).toEqual([
      "Project/folder/a",
      "Project/folder/b",
      "Project/folder/b",
      "Project/folder/c",
    ]),
  );
});
