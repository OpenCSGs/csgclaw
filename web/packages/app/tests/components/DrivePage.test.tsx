import { act, fireEvent, render, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import {
  deleteDriveEntry,
  downloadDriveEntries,
  driveFileContentURL,
  listDriveFiles,
  openDriveEntry,
  searchDriveFiles,
  uploadDriveFile,
} from "@/api/driveFiles";
import { getDriveUsage, getPersonalDrive } from "@/api/driveWorkspace";
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import { emptyAuthStatus } from "@/models/auth";
import DrivePage from "@/pages/DrivePage/DrivePage";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../helpers/queryClient";

vi.mock("@/api/driveFiles");
vi.mock("@/api/driveWorkspace");

const drive = { drive_id: "personal-alice", user_id: "alice", mount_point: "/mnt/alice", can_open_locally: true };

afterEach(() => vi.restoreAllMocks());

beforeEach(async () => {
  const actual = await vi.importActual<typeof import("@/api/driveFiles")>("@/api/driveFiles");
  vi.mocked(driveFileContentURL).mockImplementation(actual.driveFileContentURL);
  vi.mocked(getDriveUsage).mockResolvedValue({ status: "ready", used_bytes: 0, directory_bytes: {} });
});

function renderDrive(canOpen = true, route = "/drive") {
  vi.mocked(getPersonalDrive).mockResolvedValue({ ...drive, can_open_locally: canOpen });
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
    <MemoryRouter initialEntries={[route]}>
      <WorkspaceControllerProvider controller={controller}>
        <DrivePage />
      </WorkspaceControllerProvider>
    </MemoryRouter>,
    { wrapper: createQueryWrapper().wrapper },
  );
}

test("lists project folders in the sidebar and returns to the root through the breadcrumb", async () => {
  const user = userEvent.setup();
  const project = { name: "Design", path: "Design", is_dir: true, modified_at: "", mime_type: "inode/directory" };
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

test("displays and sorts remote directory sizes without a mount", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue(
    ["A", "B", "Empty", "Local"].map((name) => ({
      name,
      path: name,
      is_dir: true,

      modified_at: "",
      mime_type: "inode/directory",
    })),
  );
  vi.mocked(getDriveUsage).mockResolvedValue({
    status: "ready",
    used_bytes: 70,
    quota_bytes: 0,
    directory_bytes: { A: 50, B: 20, Empty: 0 },
  });
  renderDrive(false);
  expect(await screen.findByText("Used 70 B / Unlimited")).toBeVisible();
  const table = within(screen.getByRole("table"));
  await user.click(table.getByRole("button", { name: "Size" }));
  const rows = table.getAllByRole("row").slice(1);
  expect(rows.map((row) => within(row).getAllByRole("cell")[3].textContent)).toEqual(["50 B", "20 B", "0 B", "—"]);
});

test("finds files across projects and reveals the selected file in its own folder", async () => {
  const user = userEvent.setup();
  const content = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response("# Search result"));
  const folder = { name: "First", path: "First", is_dir: true, modified_at: "", mime_type: "" };
  const file = { ...folder, name: "Readme.md", path: "Other/docs/Readme.md", is_dir: false, size_bytes: 1 };
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) =>
    path === "" ? [folder] : path === "Other/docs" ? [file] : [],
  );
  vi.mocked(searchDriveFiles).mockResolvedValue({
    status: "ready",
    entries: [
      { path: "First/Readme.md", is_dir: false },
      { path: "Other/docs/Readme.md", is_dir: false },
    ],
  });
  renderDrive(false);
  const sidebar = within(await screen.findByRole("complementary", { name: "All projects" }));
  await user.click(await sidebar.findByRole("button", { name: "First" }));
  const input = screen.getByRole("searchbox");
  await user.type(input, "Readme");
  const results = within(await screen.findByRole("region", { name: "Search results" }));
  await user.click(await results.findByRole("button", { name: "Other/docs/Readme.md" }));
  const drawer = within(await screen.findByRole("dialog", { name: file.name }));
  expect(await drawer.findByRole("heading", { name: "Search result" })).toBeVisible();
  expect(content).toHaveBeenCalledWith(
    "api/v1/local/drive/files/content?drive_id=personal-alice&path=Other%2Fdocs%2FReadme.md",
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  );
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.getByRole("button", { name: file.name })).toHaveFocus());
  expect(input).toHaveValue("");
  expect(await screen.findByRole("checkbox", { name: "Select Readme.md" })).toBeChecked();
  expect(within(screen.getByRole("navigation", { name: "Drive location" })).getByText("Other")).toBeInTheDocument();
  expect(vi.mocked(searchDriveFiles).mock.calls.map((call) => call[1])).toEqual(["Readme"]);
});

test("shows file sizes, folder sizes, used space and quota in binary units", async () => {
  vi.mocked(listDriveFiles).mockResolvedValue([
    { path: "Reports", name: "Reports", is_dir: true, modified_at: "", mime_type: "inode/directory" },
    {
      path: "notes.txt",
      name: "notes.txt",
      is_dir: false,
      size_bytes: 10_244,
      modified_at: "",
      mime_type: "text/plain",
    },
  ]);
  vi.mocked(getDriveUsage).mockResolvedValue({
    status: "ready",
    used_bytes: 110_545,
    quota_bytes: 50 * 1024 ** 3,
    directory_bytes: { Reports: 100_301 },
  });
  renderDrive();
  expect(await screen.findByText("Used 108 KiB / 50 GiB")).toBeVisible();
  const table = within(screen.getByRole("table"));
  expect(table.getByRole("cell", { name: "98 KiB" })).toBeVisible();
  expect(table.getByRole("cell", { name: "10 KiB" })).toBeVisible();
});

test("refreshes both visible directories and usage every three seconds and immediately on return", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  const list = vi.mocked(listDriveFiles).mockClear();
  const usage = vi.mocked(getDriveUsage).mockClear();
  list.mockImplementation(async (_, path) => (path ? [documentFile] : [projectFolder]));
  usage.mockResolvedValue({ status: "calculating", directory_bytes: null });
  const view = renderDrive(true, "/drive?dir=Project");
  try {
    await screen.findByText(documentFile.name);
    expect(screen.queryByRole("button", { name: "Sync" })).toBeNull();
    expect(list.mock.calls.map(([, path]) => path)).toEqual(["", "Project"]);
    expect(usage).toHaveBeenCalledTimes(1);

    list.mockImplementation(async (_, path) =>
      path
        ? [{ ...documentFile, name: "updated.md" }]
        : [projectFolder, { ...projectFolder, name: "New project folder" }],
    );
    usage.mockResolvedValue({ status: "ready", used_bytes: 24, quota_bytes: 0, directory_bytes: {} });
    await act(() => vi.advanceTimersByTimeAsync(2_999));
    expect(list).toHaveBeenCalledTimes(2);
    expect(usage).toHaveBeenCalledTimes(1);
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(await screen.findByText("updated.md")).toBeVisible();
    expect(screen.getByRole("button", { name: "New project folder" })).toBeVisible();
    expect(screen.getByText("Used 24 B / Unlimited")).toBeVisible();

    list.mockClear();
    usage.mockClear();
    visibility.mockReturnValue("hidden");
    fireEvent(document, new Event("visibilitychange", { bubbles: true }));
    await act(() => vi.advanceTimersByTimeAsync(9_000));
    expect(list).not.toHaveBeenCalled();
    expect(usage).not.toHaveBeenCalled();

    list.mockImplementation(async (_, path) => (path ? [{ ...documentFile, name: "returned.md" }] : [projectFolder]));
    visibility.mockReturnValue("visible");
    fireEvent(document, new Event("visibilitychange", { bubbles: true }));
    expect(await screen.findByText("returned.md")).toBeVisible();
    expect(list.mock.calls.map(([, path]) => path)).toEqual(["", "Project"]);
    expect(usage).toHaveBeenCalledTimes(1);
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(usage).toHaveBeenCalledTimes(2);
  } finally {
    view.unmount();
    visibility.mockRestore();
    vi.useRealTimers();
  }
});

test("refreshes the current search results page when usage updates", async () => {
  const user = userEvent.setup();
  let name = "page-two.md";
  vi.mocked(listDriveFiles).mockResolvedValue([]);
  vi.mocked(searchDriveFiles).mockImplementation(async (_, __, cursor) =>
    cursor
      ? { status: "ready", entries: [{ path: name, is_dir: false }] }
      : { status: "ready", entries: [], next_cursor: 100 },
  );
  renderDrive();
  await user.type(await screen.findByRole("searchbox"), "page");
  await user.click(await screen.findByRole("button", { name: "Next page" }));
  expect(await screen.findByRole("button", { name })).toBeVisible();

  name = "updated-page-two.md";
  vi.mocked(getDriveUsage).mockResolvedValue({
    status: "ready",
    directory_bytes: {},
    calculated_at: "2026-12-14T01:00:00Z",
  });
  fireEvent(window, new Event("focus"));
  expect(await screen.findByRole("button", { name })).toBeVisible();
  expect(screen.getByRole("button", { name: "Previous page" })).toBeEnabled();
  vi.mocked(searchDriveFiles).mockResolvedValue({
    status: "calculating",
    calculated_at: "2026-12-14T01:00:03Z",
    entries: [],
  });
  fireEvent(window, new Event("focus"));
  expect(await screen.findByText("No matching files or folders")).toBeVisible();
});

test("previews a file in place, keeps the preview during directory refresh, and restores focus on close", async () => {
  const user = userEvent.setup();
  const name = "notes + 进度#.md";
  const content = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response("# Meeting notes"));
  vi.mocked(listDriveFiles).mockResolvedValue([
    {
      name,
      path: name,
      is_dir: false,
      size_bytes: 24,
      modified_at: "2026-12-01T09:00:00Z",
      mime_type: "text/markdown",
    },
  ]);
  renderDrive();

  const filename = await screen.findByRole("button", { name });
  filename.focus();
  await user.keyboard("{Enter}");
  const drawer = within(await screen.findByRole("dialog", { name }));
  expect(await drawer.findByRole("heading", { name: "Meeting notes" })).toBeVisible();
  expect(drawer.getByRole("link", { name: "download" })).toHaveAttribute(
    "href",
    driveFileContentURL(drive.drive_id, name),
  );
  const list = vi.mocked(listDriveFiles).mockClear();
  fireEvent(window, new Event("focus"));
  await waitFor(() => expect(list).toHaveBeenCalled());
  expect(content).toHaveBeenCalledTimes(1);
  expect(openDriveEntry).not.toHaveBeenCalled();
  await user.click(drawer.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await waitFor(() => expect(filename).toHaveFocus());

  await user.click(screen.getByRole("button", { name: `More actions for ${name}` }));
  const menu = within(screen.getByRole("menu"));
  fireEvent.keyDown(menu.getByRole("menuitem", { name: "Open locally" }), { key: "ArrowRight" });
  await user.click(await screen.findByRole("menuitem", { name: "Open containing folder" }));
  expect(openDriveEntry).toHaveBeenCalledWith(drive.drive_id, name);
});

test("uses the Workspace browser for HTML files and retries failed previews", async () => {
  const user = userEvent.setup();
  const file = { ...documentFile, name: "page.html", path: "page.html", mime_type: "text/html" };
  vi.mocked(listDriveFiles).mockResolvedValue([file]);
  const content = vi
    .spyOn(globalThis, "fetch")
    .mockResolvedValueOnce(new Response(null, { status: 404 }))
    .mockResolvedValueOnce(new Response("<h1>Drive page</h1>"));
  renderDrive(false);
  await user.click(await screen.findByRole("button", { name: file.name }));
  const drawer = within(await screen.findByRole("dialog", { name: file.name }));
  await drawer.findByRole("alert");
  await user.click(drawer.getByRole("button", { name: "Retry" }));
  expect(await drawer.findByRole("textbox", { name: "Web address" })).toBeVisible();
  expect(document.querySelector("iframe")).toHaveAttribute("sandbox", "allow-scripts allow-forms");
  expect(content).toHaveBeenCalledTimes(2);
  await user.click(drawer.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test.each(["source", "video"])(
  "reads only a prefix to distinguish .ts %s files reported as MPEG transport streams",
  async (kind) => {
    const user = userEvent.setup();
    const file = { ...documentFile, name: "sample.ts", path: "sample.ts", mime_type: "video/MP2T" };
    vi.mocked(listDriveFiles).mockResolvedValue([file]);
    const content = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(
        async () =>
          new Response(
            kind === "source" ? "export const value: number = 42;" : new Uint8Array([0x47, 0x00, 0x1f, 0xff]),
          ),
      );
    renderDrive(false);
    await user.click(await screen.findByRole("button", { name: file.name }));
    const drawer = await screen.findByRole("dialog", { name: file.name });
    const url = driveFileContentURL(drive.drive_id, file.path);
    if (kind === "source") {
      await waitFor(() =>
        expect(drawer.querySelector('[data-language="typescript"]')).toHaveTextContent(
          "export const value: number = 42;",
        ),
      );
    } else {
      expect(await within(drawer).findByLabelText(file.name, { selector: "video" })).toHaveAttribute("src", url);
      expect(content).toHaveBeenCalledTimes(1);
    }
    expect(content).toHaveBeenNthCalledWith(
      1,
      url,
      expect.objectContaining({ headers: { Range: expect.stringMatching(/^bytes=0-\d+$/) } }),
    );
  },
);

test("shows availability for an unsupported login environment without accessing files", async () => {
  vi.mocked(getPersonalDrive).mockRejectedValueOnce({ code: "drive_service_unavailable" });
  vi.mocked(listDriveFiles).mockClear();
  renderDrive();
  expect(await screen.findByRole("alert")).toHaveTextContent("Drive is not available in this environment yet.");
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  expect(listDriveFiles).not.toHaveBeenCalled();
});

test("uploads a selected file to the current directory", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([projectFolder]);
  const upload = vi.mocked(uploadDriveFile).mockReset().mockResolvedValue(undefined);
  const { container } = renderDrive();
  const sidebar = within(await screen.findByRole("complementary", { name: "All projects" }));
  await user.click(await sidebar.findByRole("button", { name: "Project" }));
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  const file = new File(["example"], "notes.txt");
  await user.upload(input, file);
  expect(upload).toHaveBeenCalledWith(drive.drive_id, "Project/notes.txt", file, expect.any(AbortSignal));
  expect(input).toHaveValue("");
});

test("resumes a folder upload at the failed file in its original directory", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([
    { name: "Project", path: "Project", is_dir: true, modified_at: "", mime_type: "" },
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

const documentFile = {
  name: "notes.md",
  path: "notes.md",
  is_dir: false,
  size_bytes: 24,
  modified_at: "",
  mime_type: "",
};
const projectFolder = { ...documentFile, name: "Project", path: "Project", is_dir: true };

test("confirms a mixed selection and retries only the entries still to delete", async () => {
  const user = userEvent.setup();
  const directory = "Design";
  let children = [documentFile, projectFolder];
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) =>
    path === directory
      ? children.map((entry) => ({ ...entry, path: directory + "/" + entry.name }))
      : [{ ...projectFolder, name: directory, path: directory }],
  );
  const remove = vi.mocked(deleteDriveEntry).mockReset();
  remove
    .mockImplementationOnce(async () => {
      children = [documentFile];
    })
    .mockRejectedValueOnce({ code: "drive_file_transfer_failed" })
    .mockImplementationOnce(async () => {
      children = [];
    });
  renderDrive();
  const sidebar = within(await screen.findByRole("complementary", { name: "All projects" }));
  await user.click(await sidebar.findByRole("button", { name: directory }));
  await screen.findByText(documentFile.name);
  await user.click(screen.getByRole("checkbox", { name: "Select all" }));
  expect(screen.getByText("2 selected")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Delete" }));
  let dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText("Design/Project")).toBeVisible();
  expect(dialog.getByText("Design/notes.md")).toBeVisible();
  await user.click(dialog.getByRole("button", { name: "Cancel" }));
  expect(remove).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Delete" }));
  dialog = within(screen.getByRole("dialog"));
  await user.click(dialog.getByRole("button", { name: "Delete" }));
  expect(await dialog.findByRole("alert")).toHaveTextContent("Could not delete notes.md");
  expect(dialog.queryByText("Design/Project")).toBeNull();
  expect(dialog.getByText("Design/notes.md")).toBeVisible();
  await user.click(dialog.getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(remove.mock.calls).toEqual([
    [drive.drive_id, "Design/Project", true],
    [drive.drive_id, "Design/notes.md", false],
    [drive.drive_id, "Design/notes.md", false],
  ]);
  expect(await screen.findByText("This directory is empty")).toBeVisible();
});

test("offers a direct download for the file row independently of the checked items", async () => {
  const user = userEvent.setup();
  const name = "notes + 进度#.md";
  const file = { ...documentFile, name, path: `Design/${name}` };
  const folder = { ...projectFolder, path: "Design/Project" };
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path === "Design" ? [file, folder] : []));
  renderDrive(false, "/drive?dir=Design");

  await user.click(await screen.findByRole("checkbox", { name: "Select Project" }));
  await user.click(screen.getByRole("button", { name: `More actions for ${name}` }));
  const download = screen.getByRole("menuitem", { name: "Download" });
  expect(download).toHaveAttribute("href", driveFileContentURL(drive.drive_id, file.path));
  expect(download).toHaveAttribute("download", name);
  await user.keyboard("{Escape}");
  expect(screen.getByRole("checkbox", { name: "Select Project" })).toBeChecked();

  await user.click(screen.getByRole("button", { name: "More actions for Project" }));
  expect(screen.queryByRole("menuitem", { name: "Download" })).toBeNull();
  expect(screen.getByRole("menuitem", { name: "Delete" })).toBeVisible();
});

test("downloads a mixed selection, retries a failed download and clears the selection", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([documentFile, projectFolder]);
  const download = vi
    .mocked(downloadDriveEntries)
    .mockReset()
    .mockRejectedValueOnce({ code: "drive_file_transfer_failed" })
    .mockResolvedValueOnce({ filename: "drive-download.zip", blob: new Blob(["contents"]) });
  const clicked: string[] = [];
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    clicked.push(this.download);
  });
  renderDrive(false);
  await screen.findByText(documentFile.name);
  await user.click(screen.getByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Could not access the file");
  await user.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(download).toHaveBeenCalledWith(
    drive.drive_id,
    "",
    [
      { name: projectFolder.name, is_dir: true },
      { name: documentFile.name, is_dir: false },
    ],
    expect.any(AbortSignal),
  );
  expect(clicked).toEqual(["drive-download.zip"]);
  click.mockRestore();
  await user.click(screen.getByRole("button", { name: "Clear selection" }));
  expect(screen.queryByRole("button", { name: "Download" })).toBeNull();
  expect(screen.getAllByRole("checkbox").every((box) => box.getAttribute("aria-checked") === "false")).toBe(true);
});

test("preserves the checked type across a directory refresh and requires reselection on conflict", async () => {
  const user = userEvent.setup();
  let entry = documentFile;
  vi.mocked(listDriveFiles).mockImplementation(async () => [entry]);
  const download = vi.mocked(downloadDriveEntries).mockReset().mockRejectedValue({
    code: "drive_download_type_changed",
    filePath: documentFile.name,
  });
  renderDrive(false);
  const checkbox = await screen.findByRole("checkbox", { name: "Select notes.md" });
  await user.click(checkbox);
  entry = { ...documentFile, is_dir: true };
  fireEvent(document, new Event("visibilitychange", { bubbles: true }));
  await within(screen.getByRole("table")).findByRole("button", { name: documentFile.name });
  vi.mocked(listDriveFiles).mockClear();
  await user.click(screen.getByRole("button", { name: "Download" }));
  expect(download).toHaveBeenCalledWith(
    drive.drive_id,
    "",
    [{ name: documentFile.name, is_dir: false }],
    expect.any(AbortSignal),
  );
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("“notes.md” changed type. Select it again.");
  expect(within(alert).queryByRole("button")).toBeNull();
  expect(listDriveFiles).toHaveBeenCalledWith(drive.drive_id, "", expect.any(AbortSignal));
  expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
  await user.click(checkbox);
  await user.click(screen.getByRole("button", { name: "Download" }));
  expect(download).toHaveBeenLastCalledWith(
    drive.drive_id,
    "",
    [{ name: documentFile.name, is_dir: true }],
    expect.any(AbortSignal),
  );
});
