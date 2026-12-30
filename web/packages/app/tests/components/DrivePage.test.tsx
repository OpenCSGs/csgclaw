import { webcrypto } from "node:crypto";
import * as recovery from "@/components/business/DriveTransfers/downloadRecovery";
import * as downloadAPI from "@/api/driveDownloads";
import { DRIVE_DOWNLOAD_PREFIX, DRIVE_UPLOAD_PREFIX } from "@/shared/storage/keys";
import { act, fireEvent, render, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, MemoryRouter, Route, Routes } from "react-router-dom";
import {
  createDriveDirectory,
  type DriveFile,
  deleteDriveEntry,
  ensureDriveDirectory,
  downloadDriveEntries,
  driveFileContentURL,
  listDriveFiles,
  openDriveEntry,
  searchDriveFiles,
  uploadDriveFile,
} from "@/api/driveFiles";
import { getDriveUsage, getPersonalDrive } from "@/api/driveWorkspace";
import * as multipart from "@/api/driveUploads";
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import { emptyAuthStatus } from "@/models/auth";
import DrivePage from "@/pages/DrivePage/DrivePage";
import { uploadTasks } from "@/components/business/DriveTransfers/useDriveTransfers";
import { WorkspaceMainPanel } from "@/pages/WorkspacePage/components/WorkspaceMainPanel";
import { WorkspaceOverlays } from "@/pages/WorkspacePage/components/WorkspaceOverlays";
import { createTranslator } from "@/shared/i18n";
import * as platform from "@/shared/platform/desktopBridge";
import { createQueryWrapper } from "../helpers/queryClient";

vi.mock("@/api/driveFiles");
vi.mock("@/api/driveWorkspace");

const drive = { drive_id: "personal-alice", user_id: "alice", mount_point: "/mnt/alice", can_open_locally: true };

afterEach(() => vi.restoreAllMocks());

beforeEach(async () => {
  for (const key of Object.keys(localStorage)) if (key.startsWith(DRIVE_UPLOAD_PREFIX)) localStorage.removeItem(key);
  vi.clearAllMocks();
  const actual = await vi.importActual<typeof import("@/api/driveFiles")>("@/api/driveFiles");
  vi.mocked(driveFileContentURL).mockImplementation(actual.driveFileContentURL);
  vi.mocked(getDriveUsage).mockResolvedValue({ status: "ready", used_bytes: 0, directory_bytes: {} });
});

function workspace(route: string, userID = drive.user_id, onOpenChange?: (open: boolean) => void, site = "") {
  const t = createTranslator("en");
  const controller = {
    t,
    activePane: { type: "drive", id: "" },
    floatingChatProps: onOpenChange
      ? { avatarFallback: "M", chatProps: null, locale: "en", open: false, t, title: "Manager", onOpenChange }
      : undefined,
    sidebarProps: {
      t,
      locale: "en",
      authStatus: {
        ...emptyAuthStatus(),
        authenticated: true,
        user_id: userID,
        base_url: site,
        user_uuid: userID + "-uuid",
      },
    },
  } as WorkspaceController;
  return (
    <MemoryRouter initialEntries={[route]}>
      <WorkspaceControllerProvider controller={controller}>
        <Link to="/agents">Agents</Link>
        <Link to="/drive">Drive</Link>
        <Routes>
          <Route element={<WorkspaceMainPanel />}>
            <Route path="/drive" element={<DrivePage />} />
            <Route path="/agents" element={<h1>Agent overview</h1>} />
          </Route>
        </Routes>
        {onOpenChange && <WorkspaceOverlays />}
      </WorkspaceControllerProvider>
    </MemoryRouter>
  );
}

function renderDrive(canOpen = true, route = "/drive") {
  vi.mocked(getPersonalDrive).mockResolvedValue({ ...drive, can_open_locally: canOpen });
  return render(workspace(route), { wrapper: createQueryWrapper().wrapper });
}

async function openTransfers(user: ReturnType<typeof userEvent.setup>) {
  const trigger = await screen.findByRole("button", { name: "Transfers" });
  if (trigger.getAttribute("aria-expanded") !== "true") await user.click(trigger);
  return within(await screen.findByRole("region", { name: "Transfers" }));
}

// These tests exercise the original attachment API used by desktop shells
// without range IPC. Resumable transfers have their own transport tests.
function mockAttachmentDownload() {
  vi.spyOn(recovery, "createDownload").mockReturnValue(undefined);
  return vi.mocked(downloadDriveEntries);
}

function pauseRefresh() {
  let resume!: () => void;
  const pending = new Promise<void>((resolve) => {
    resume = resolve;
  });
  return { pending, resume };
}

test("shows real mount status and supports retry without losing the drive page", async () => {
  const user = userEvent.setup();
  vi.mocked(getPersonalDrive).mockResolvedValue({ ...drive, can_open_locally: false, mount_status: "not_mounted" });
  vi.mocked(listDriveFiles).mockImplementation(async (_id, _path, _signal, requireMount) => {
    if (requireMount) throw new Error("Mount unavailable");
    return [];
  });
  render(workspace("/drive"), { wrapper: createQueryWrapper().wrapper });
  await screen.findByText("Not mounted");
  await user.click(screen.getByRole("button", { name: "Mount drive" }));
  await screen.findByRole("button", { name: "Retry mount" });
  expect(await screen.findByText("Mount failed")).toBeVisible();
  expect(listDriveFiles).toHaveBeenCalledWith(drive.drive_id, "", undefined, true);
  vi.mocked(listDriveFiles).mockResolvedValue([]);
  vi.mocked(getPersonalDrive).mockResolvedValue({ ...drive, mount_status: "mounted" });
  await user.click(screen.getByRole("button", { name: "Retry mount" }));
  expect(await screen.findByText("Drive mounted")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Mount drive" })).not.toBeInTheDocument();
});

test("refreshes the mount status without resetting the directory view", async () => {
  vi.useFakeTimers();
  vi.mocked(getPersonalDrive).mockResolvedValue({ ...drive, mount_status: "not_mounted" });
  mockProject([documentFile]);
  const view = render(workspace("/drive"), { wrapper: createQueryWrapper().wrapper });
  try {
    await act(() => vi.advanceTimersByTimeAsync(50));
    expect(screen.getByText("Not mounted")).toBeVisible();
    const checkbox = screen.getByRole("checkbox", { name: "Select notes.md" });
    fireEvent.click(checkbox);
    vi.mocked(getPersonalDrive).mockResolvedValue({ ...drive, mount_status: "mounted" });
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(screen.getByText("Drive mounted")).toBeVisible();
    expect(checkbox).toBeChecked();
  } finally {
    view.unmount();
    vi.useRealTimers();
  }
});

function project(name: string): DriveFile {
  return { name, path: name, is_dir: true, mime_type: "inode/directory" };
}
function inProject(entry: DriveFile): DriveFile {
  return { ...entry, path: "Target/" + entry.name };
}
function mockProject(entries: DriveFile[]) {
  return vi
    .mocked(listDriveFiles)
    .mockImplementation(async (_, path) => (path === "" ? [project("Target")] : entries.map(inProject)));
}

test("starts in the first project and keeps breadcrumb navigation inside it", async () => {
  const user = userEvent.setup();
  const folder = { ...project("Assets"), path: "Design/Assets" };
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) =>
    path === "" ? [documentFile, project("Design"), project("Notes")] : path === "Design" ? [folder] : [],
  );
  renderDrive();
  const sidebar = within(await screen.findByRole("complementary", { name: "All projects" }));
  expect(sidebar.getByRole("button", { name: "Design" })).toHaveAttribute("aria-current", "page");
  expect(screen.queryByText(documentFile.name)).toBeNull();
  await user.click(await screen.findByRole("button", { name: "Assets" }));
  const crumb = within(screen.getByRole("navigation", { name: "Drive location" }));
  expect(crumb.queryByText("All projects")).toBeNull();
  await user.click(crumb.getByRole("button", { name: "Design" }));
  expect(await screen.findByRole("button", { name: "Assets" })).toBeVisible();
  await user.click(sidebar.getByRole("button", { name: "Notes" }));
  expect(await screen.findByText("This directory is empty")).toBeVisible();
});

test("requires a project before uploading and enters it on creation", async () => {
  const user = userEvent.setup();
  let projects: DriveFile[] = [];
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path ? [] : projects));
  vi.mocked(createDriveDirectory)
    .mockReset()
    .mockImplementation(async (_, path) => {
      projects = [project(path)];
    });
  const upload = vi.mocked(uploadDriveFile).mockReset().mockResolvedValue(undefined);
  const { container } = renderDrive();
  expect(await screen.findByRole("heading", { name: "Create your first project" })).toBeVisible();
  expect(screen.queryByRole("table")).toBeNull();
  expect(screen.queryByRole("button", { name: "Upload" })).toBeNull();
  expect(screen.queryByRole("button", { name: "New folder" })).toBeNull();
  expect(container.querySelector("input[type=file]")).toBeNull();
  await user.click(screen.getByRole("button", { name: "New project" }));
  const dialog = within(screen.getByRole("dialog"));
  await user.type(dialog.getByRole("textbox"), "New design");
  await user.click(dialog.getByRole("button", { name: "Create" }));
  await screen.findByText("This directory is empty");
  expect(screen.getByRole("button", { name: "New design" })).toHaveAttribute("aria-current", "page");
  const file = new File(["hi"], "draft.md");
  await user.upload(container.querySelector<HTMLInputElement>("input[type=file]:not([webkitdirectory])")!, file);
  expect(upload).toHaveBeenCalledWith(
    drive.drive_id,
    "New design/draft.md",
    file,
    expect.any(AbortSignal),
    expect.any(Function),
    undefined,
  );
});

test("targets the chosen project without changing the active folder or its selection", async () => {
  const user = userEvent.setup();
  let projects = [project("Design"), project("Other")];
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) =>
    !path ? projects : path === "Design/docs" ? [{ ...documentFile, path: "Design/docs/notes.md" }] : [],
  );
  const open = vi.mocked(openDriveEntry).mockReset().mockResolvedValue(undefined);
  const download = mockAttachmentDownload()
    .mockReset()
    .mockResolvedValue({ filename: "Other.zip", blob: new Blob(["zip"]) });
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  const remove = vi
    .mocked(deleteDriveEntry)
    .mockReset()
    .mockImplementation(async (_, path) => {
      projects = projects.filter((p) => p.name !== path);
    });
  renderDrive(true, "/drive?dir=Design%2Fdocs");
  const check = await screen.findByRole("checkbox", { name: "Select notes.md" });
  await user.click(check);
  const more = screen.getByRole("button", { name: "Project actions for Other" });
  await user.click(more);
  expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual([
    "Open locally",
    "Download project (ZIP)",
    "Delete project",
  ]);
  await user.click(screen.getByRole("menuitem", { name: "Open locally" }));
  expect(open).toHaveBeenCalledWith(drive.drive_id, "Other");
  await user.click(more);
  await user.click(screen.getByRole("menuitem", { name: "Download project (ZIP)" }));
  await waitFor(() =>
    expect(download).toHaveBeenCalledWith(
      drive.drive_id,
      "",
      [{ name: "Other", is_dir: true }],
      expect.any(AbortSignal),
      expect.any(Function),
    ),
  );
  await user.keyboard("{Escape}");
  await user.click(more);
  await user.click(screen.getByRole("menuitem", { name: "Delete project" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByText("Other")).toBeVisible();
  await user.click(dialog.getByRole("button", { name: "Cancel" }));
  expect(remove).not.toHaveBeenCalled();
  await user.click(more);
  await user.click(screen.getByRole("menuitem", { name: "Delete project" }));
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(more).not.toBeInTheDocument());
  expect(remove).toHaveBeenCalledWith(drive.drive_id, "Other", true);
  expect(check).toBeChecked();
});

test("selects another project after deletion and returns to creation after the last project", async () => {
  const user = userEvent.setup();
  let projects = [project("First"), project("Second")];
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path ? [] : projects));
  vi.mocked(deleteDriveEntry)
    .mockReset()
    .mockImplementation(async (_, path) => {
      projects = projects.filter((p) => p.name !== path);
    });
  renderDrive(false, "/drive?dir=First%2Fnested");
  for (const name of ["First", "Second"]) {
    const sidebar = within(await screen.findByRole("complementary", { name: "All projects" }));
    expect(sidebar.getByRole("button", { name })).toHaveAttribute("aria-current", "page");
    await user.click(screen.getByRole("button", { name: "Project actions for " + name }));
    expect(screen.getByRole("menuitem", { name: "Open locally" })).toHaveAttribute("aria-disabled", "true");
    await user.click(screen.getByRole("menuitem", { name: "Delete project" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(sidebar.queryByRole("button", { name })).not.toBeInTheDocument());
  }
  expect(await screen.findByText("Create your first project")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Upload" })).toBeNull();
});

test("keeps the active project across refreshes and closes a stale folder dialog when the project disappears", async () => {
  const user = userEvent.setup();
  let projects = [project("First")];
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path ? [] : projects));
  renderDrive();
  await screen.findByText("This directory is empty");
  projects = [project("Earlier"), ...projects];
  fireEvent(window, new Event("focus"));
  await screen.findByRole("button", { name: "Earlier" });
  expect(screen.getByRole("button", { name: "First" })).toHaveAttribute("aria-current", "page");
  await user.click(screen.getByRole("button", { name: "New folder" }));
  await user.type(screen.getByRole("textbox"), "Draft");
  projects = [project("Earlier")];
  fireEvent(window, new Event("focus"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.getByRole("button", { name: "Earlier" })).toHaveAttribute("aria-current", "page");
  expect(createDriveDirectory).not.toHaveBeenCalled();
});

test("keeps existing root files accessible through search without enabling root uploads", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([documentFile]);
  vi.mocked(searchDriveFiles).mockResolvedValue({ status: "ready", entries: [documentFile] });
  vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response("# Notes"));
  renderDrive(false, "/drive?dir=deleted");
  await screen.findByText("Create your first project");
  expect(screen.queryByRole("table")).toBeNull();
  await user.type(screen.getByRole("searchbox"), "notes");
  await user.click(await screen.findByRole("button", { name: documentFile.name }));
  expect(await screen.findByRole("dialog", { name: documentFile.name })).toBeVisible();
  await user.keyboard("{Escape}");
  await user.clear(screen.getByRole("searchbox"));
  expect(screen.queryByRole("button", { name: "Upload" })).toBeNull();
});

test("keeps folders without a modification time last in either sort direction", async () => {
  const user = userEvent.setup();
  const folder = { is_dir: true, mime_type: "inode/directory" };
  mockProject([
    { ...folder, name: "Awaiting scan", path: "Awaiting scan" },
    { ...folder, name: "October", path: "October", modified_at: "2026-10-01T08:00:00Z" },
    { ...folder, name: "November", path: "November", modified_at: "2026-11-01T08:00:00Z" },
  ]);
  renderDrive();
  const table = within(await screen.findByRole("table"));
  await table.findByRole("button", { name: "October" });
  const times = () =>
    table
      .getAllByRole("row")
      .slice(1)
      .map((row) => {
        const cell = within(row).getAllByRole("cell")[4];
        return cell.querySelector("time")?.dateTime ?? cell.textContent;
      });
  expect(times()).toEqual(["2026-11-01T08:00:00Z", "2026-10-01T08:00:00Z", "—"]);
  await user.click(table.getByRole("button", { name: "Modified" }));
  expect(times()).toEqual(["2026-10-01T08:00:00Z", "2026-11-01T08:00:00Z", "—"]);
});

test("displays and sorts remote directory sizes without a mount", async () => {
  const user = userEvent.setup();
  mockProject(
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
    path === "" ? [folder, project("Other")] : path === "Other/docs" ? [file] : [],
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
  const dialog = await screen.findByRole("dialog", { name: file.name });
  const drawer = within(dialog);
  expect(dialog.querySelector('header [data-kind="text"]')).toBeInTheDocument();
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
  mockProject([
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
    const file = await screen.findByText(documentFile.name);
    expect(screen.queryByRole("button", { name: "Sync" })).toBeNull();
    expect(list.mock.calls.map(([, path]) => path)).toEqual(["", "Project"]);
    expect(usage).toHaveBeenCalledTimes(1);

    const { pending, resume } = pauseRefresh();
    list.mockImplementation(async (_, path) => {
      await pending;
      return path
        ? [{ ...documentFile, name: "updated.md" }]
        : [projectFolder, { ...projectFolder, name: "New project folder" }];
    });
    usage.mockResolvedValue({ status: "ready", used_bytes: 24, quota_bytes: 0, directory_bytes: {} });
    await act(() => vi.advanceTimersByTimeAsync(2_999));
    expect(list).toHaveBeenCalledTimes(2);
    expect(usage).toHaveBeenCalledTimes(1);
    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(await screen.findByText("Used 24 B / Unlimited")).toBeVisible();
    expect(screen.getByText(documentFile.name)).toBe(file);
    expect(screen.queryByText("Loading directory…")).toBeNull();
    resume();
    expect(await screen.findByText("updated.md")).toBeVisible();
    expect(screen.getByRole("button", { name: "New project folder" })).toBeVisible();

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

function reconnect() {
  fireEvent(window, new Event("offline"));
  fireEvent(window, new Event("online"));
}

test("keeps files selected after a transient reconnect failure and retries only until recovery", async () => {
  vi.useFakeTimers();
  const personal = vi.mocked(getPersonalDrive).mockClear();
  const list = mockProject([documentFile]).mockClear();
  const view = renderDrive();
  try {
    await act(() => vi.advanceTimersByTimeAsync(50));
    const checkbox = screen.getByRole("checkbox", { name: "Select notes.md" });
    fireEvent.click(checkbox);
    personal.mockRejectedValueOnce({ status: 502 });
    reconnect();
    await act(() => vi.advanceTimersByTimeAsync(50));
    expect(screen.getByRole("alert")).toBeVisible();
    expect(checkbox).toBeVisible();
    expect(checkbox).toBeChecked();

    const calls = list.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(personal).toHaveBeenCalledTimes(3);
    expect(list.mock.calls.length).toBeGreaterThan(calls);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(checkbox).toBeChecked();
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(personal).toHaveBeenCalledTimes(3);
  } finally {
    view.unmount();
    vi.useRealTimers();
  }
});

test("keeps a failed initial Drive request visible during the next attempt", async () => {
  const { pending, resume } = pauseRefresh();
  const personal = vi
    .mocked(getPersonalDrive)
    .mockClear()
    .mockRejectedValueOnce(new TypeError("offline"))
    .mockReturnValueOnce(pending.then(() => drive));
  mockProject([documentFile]);
  renderDrive();
  const alert = await screen.findByRole("alert");
  reconnect();
  await waitFor(() => expect(personal).toHaveBeenCalledTimes(2));
  expect(screen.getByRole("alert")).toBe(alert);
  expect(screen.queryByText("Loading Drive directories…")).toBeNull();
  resume();
  expect(await screen.findByText(documentFile.name)).toBeVisible();
});

test.each([401, 403])("hides cached files after a %i response from the personal Drive endpoint", async (status) => {
  const personal = vi.mocked(getPersonalDrive).mockClear();
  mockProject([documentFile]);
  renderDrive();
  await screen.findByText(documentFile.name);
  personal.mockRejectedValueOnce({ status, code: "drive_access_denied" }).mockRejectedValueOnce({ status: 502 });
  reconnect();
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("table")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screen.getByRole("alert")).not.toHaveTextContent("Drive denied access"));
  expect(screen.queryByRole("table")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText(documentFile.name)).toBeVisible();
});

test("shows intermittent directory errors below the table and preserves the same rows", async () => {
  const list = mockProject([documentFile]);
  renderDrive();
  const file = await screen.findByText(documentFile.name);
  const table = screen.getByRole("table");
  for (let i = 0; i < 2; i++) {
    list.mockRejectedValueOnce({ status: 502 });
    fireEvent(window, new Event("focus"));
    const alert = await screen.findByRole("alert");
    expect(table.compareDocumentPosition(alert)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(file).toBeVisible();
    fireEvent(window, new Event("focus"));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(screen.getByText(documentFile.name)).toBe(file);
  }
});

test("keeps the last scan failure visible until capacity and search results recover", async () => {
  vi.useFakeTimers();
  mockProject([]);
  const usage = vi.mocked(getDriveUsage).mockResolvedValue({ status: "unavailable", directory_bytes: null });
  const search = vi.mocked(searchDriveFiles).mockResolvedValue({ status: "unavailable", entries: [] });
  const view = renderDrive();
  try {
    await act(() => vi.advanceTimersByTimeAsync(50));
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "note" } });
    await act(() => vi.advanceTimersByTimeAsync(200));
    await act(() => vi.advanceTimersByTimeAsync(50));
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Could not refresh search results");

    usage.mockResolvedValue({ status: "calculating", directory_bytes: null });
    search.mockResolvedValue({ status: "calculating", entries: [] });
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(screen.getByText("Used Unavailable / Unavailable")).toBeVisible();
    expect(screen.getByRole("alert")).toBe(alert);
    expect(screen.queryByText("Searching…")).toBeNull();

    const calculated_at = "2026-12-14T01:00:00Z";
    usage.mockResolvedValue({ status: "calculating", calculated_at, used_bytes: 24, directory_bytes: {} });
    search.mockResolvedValue({ status: "calculating", calculated_at, entries: [documentFile] });
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("Used 24 B / Unavailable")).toBeVisible();
    expect(screen.getByRole("button", { name: documentFile.name })).toBeVisible();
  } finally {
    view.unmount();
    vi.useRealTimers();
  }
});

test("keeps the error and unavailable capacity in place while polling, then shows the recovered directory", async () => {
  vi.useFakeTimers();
  const list = vi.mocked(listDriveFiles).mockRejectedValue({ code: "drive_access_denied" });
  const usage = vi.mocked(getDriveUsage).mockRejectedValue(new Error("offline"));
  const view = renderDrive();
  try {
    await act(() => vi.advanceTimersByTimeAsync(50));
    const alert = screen.getByRole("alert");
    const retry = screen.getByRole("button", { name: "Retry" });
    expect(alert).toHaveTextContent("Drive denied access");
    expect(screen.getByText("Used Unavailable / Unavailable")).toBeVisible();

    const { pending, resume } = pauseRefresh();
    list.mockImplementation(async (_, path) => {
      await pending;
      return path ? [inProject(documentFile)] : [project("Target")];
    });
    usage.mockReturnValue(
      pending.then(() => ({ status: "ready", used_bytes: 24, quota_bytes: 0, directory_bytes: {} })),
    );
    await act(() => vi.advanceTimersByTimeAsync(3_000));
    expect(screen.getByRole("alert")).toBe(alert);
    expect(alert).toHaveTextContent("Drive denied access");
    expect(retry).toBeVisible();
    expect(screen.getByText("Used Unavailable / Unavailable")).toBeVisible();
    expect(screen.queryByText("Loading directory…")).toBeNull();
    expect(screen.queryByText("This directory is empty")).toBeNull();

    resume();
    await act(() => vi.advanceTimersByTimeAsync(50));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText(documentFile.name)).toBeVisible();
    expect(screen.getByText("Used 24 B / Unlimited")).toBeVisible();
  } finally {
    view.unmount();
    vi.useRealTimers();
  }
});

test("keeps search errors visible until a focus refresh finishes", async () => {
  mockProject([]);
  const search = vi.mocked(searchDriveFiles).mockRejectedValue(new Error("offline"));
  renderDrive();
  fireEvent.change(await screen.findByRole("searchbox"), { target: { value: "note" } });
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Could not refresh search results");
  const { pending, resume } = pauseRefresh();
  search.mockReturnValueOnce(pending.then(() => ({ status: "ready", entries: [documentFile] })));
  vi.mocked(getDriveUsage).mockResolvedValue({ status: "ready", used_bytes: 24, quota_bytes: 0, directory_bytes: {} });
  fireEvent(window, new Event("focus"));
  await screen.findByText("Used 24 B / Unlimited");
  expect(screen.getByRole("alert")).toBe(alert);
  expect(screen.queryByText("Searching…")).toBeNull();
  resume();
  expect(await screen.findByRole("button", { name: documentFile.name })).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("refreshes the current search results page when usage updates", async () => {
  const user = userEvent.setup();
  let name = "page-two.md";
  mockProject([]);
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
  mockProject([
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
    driveFileContentURL(drive.drive_id, "Target/" + name),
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
  expect(openDriveEntry).toHaveBeenCalledWith(drive.drive_id, "Target/" + name);
});

test("uses the Workspace browser for HTML files and retries failed previews", async () => {
  const user = userEvent.setup();
  const file = { ...documentFile, name: "page.html", path: "page.html", mime_type: "text/html" };
  mockProject([file]);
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
    mockProject([file]);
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
    const url = driveFileContentURL(drive.drive_id, inProject(file).path);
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

test("groups nested uploads by their top-level folder and keeps individual files separate", () => {
  const files = ["A/sub/a.txt", "b.txt", "B/a.txt", "A/c.txt", "d.txt"].map((path) => {
    const file = new File(["aa"], path.split("/").pop()!);
    if (path.includes("/")) Object.defineProperty(file, "webkitRelativePath", { value: path });
    return file;
  });
  expect(uploadTasks("Design", files)).toMatchObject([
    { name: "A", is_dir: true, files: [files[0], files[3]], total: 4 },
    { name: "b.txt", is_dir: false, total: 2 },
    { name: "B", is_dir: true, total: 2 },
    { name: "d.txt", is_dir: false, total: 2 },
  ]);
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
  expect(upload).toHaveBeenCalledWith(
    drive.drive_id,
    "Project/notes.txt",
    file,
    expect.any(AbortSignal),
    expect.any(Function),
    undefined,
  );
  expect(await screen.findByText("Upload 1")).toBeVisible();
  expect(input).toHaveValue("");
});

test.each(["Overwrite", "Keep both", "Skip"])("resolves a single upload conflict with %s", async (choice) => {
  const user = userEvent.setup();
  mockProject([documentFile]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockRejectedValueOnce({ code: "drive_file_exists" })
    .mockResolvedValue(choice === "Keep both" ? "notes (2).md" : undefined);
  const { container } = renderDrive();
  await screen.findByText(documentFile.name);
  const file = new File(["new"], documentFile.name);
  await user.upload(container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!, file);
  const panel = within(await screen.findByRole("region", { name: "Transfers" }));
  expect(await panel.findByText("Action needed")).toBeVisible();
  expect(panel.queryByRole("button", { name: "Retry" })).toBeNull();
  expect(upload).toHaveBeenCalledTimes(1);
  await user.click(panel.getByRole("button", { name: choice }));
  expect(await panel.findByText(choice === "Skip" ? "Skipped" : "Completed")).toBeVisible();
  expect(panel.queryByRole("alert")).toBeNull();
  expect(upload).toHaveBeenCalledTimes(choice === "Skip" ? 1 : 2);
  if (choice !== "Skip") {
    expect(upload.mock.calls[1][1]).toBe("Target/" + file.name);
    expect(upload.mock.calls[1][5]).toBe(choice === "Overwrite" ? "overwrite" : "rename");
    expect(panel.getByText(choice === "Overwrite" ? file.name : "notes (2).md")).toBeVisible();
  }
});

test("offers only auto-rename and skip when a folder has the same name", async () => {
  const user = userEvent.setup();
  mockProject([]);
  vi.mocked(uploadDriveFile).mockReset().mockRejectedValueOnce({ code: "drive_upload_folder_exists" });
  const { container } = renderDrive();
  await screen.findByText("This directory is empty");
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  await user.upload(input, new File(["new"], "reports"));
  expect(await screen.findByRole("alert")).toHaveTextContent("“Target/reports” is a folder");
  expect(screen.queryByRole("button", { name: "Overwrite" })).toBeNull();
  expect(screen.getByRole("button", { name: "Keep both" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Skip" })).toBeVisible();
});

test("resolves concurrent conflicts in one folder individually without resending other files", async () => {
  const user = userEvent.setup();
  mockProject([]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockImplementation(async (_, path, _file, _signal, _progress, action) => {
      if (!action && !path.endsWith("ok.txt")) throw { code: "drive_file_exists" };
      if (action === "rename") return "second (1).txt";
    });
  const { container } = renderDrive();
  await screen.findByText("This directory is empty");
  const files = ["first.txt", "second.txt", "third.txt", "ok.txt"].map((name) => {
    const file = new File(["new"], name);
    Object.defineProperty(file, "webkitRelativePath", { value: "folder/sub/" + name });
    return file;
  });
  fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
  expect(await screen.findByRole("alert")).toHaveTextContent("folder/sub/first.txt");
  await user.click(screen.getByRole("link", { name: "Agents" }));
  await openTransfers(user);
  await user.click(screen.getByRole("button", { name: "Overwrite" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("folder/sub/second.txt");
  await user.click(screen.getByRole("button", { name: "Keep both" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("folder/sub/third.txt");
  await user.click(screen.getByRole("button", { name: "Skip" }));
  expect(await screen.findByText("Skipped 1")).toBeVisible();
  expect(screen.getAllByRole("progressbar")).toHaveLength(1);
  expect(screen.getByRole("progressbar", { name: "folder" })).toHaveAttribute("aria-valuenow", "100");
  expect(upload.mock.calls.slice(4).map((call) => [call[1], call[5]])).toEqual([
    ["Target/folder/sub/first.txt", "overwrite"],
    ["Target/folder/sub/second.txt", "rename"],
  ]);
});

test("uploads up to ten files across batches and fills a free slot without waiting for earlier files", async () => {
  const user = userEvent.setup();
  mockProject([]);
  const finish: (() => void)[] = [];
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockImplementation(() => new Promise<void>((resolve) => finish.push(resolve)));
  const { container } = renderDrive(false);
  await screen.findByText("This directory is empty");
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  const files = Array.from({ length: 12 }, (_, i) => new File(["a"], i + ".txt"));
  await user.upload(input, files.slice(0, 6));
  await user.upload(input, files.slice(6));
  expect(upload).toHaveBeenCalledTimes(10);
  expect(screen.getAllByText("Queued")).toHaveLength(2);
  await user.click(screen.getByRole("link", { name: "Agents" }));
  await act(async () => finish[8]());
  expect(upload).toHaveBeenCalledTimes(11);
  expect(upload.mock.calls[10][1]).toBe("Target/10.txt");
  await act(async () => finish[2]());
  expect(upload).toHaveBeenCalledTimes(12);
  await act(async () => finish.forEach((resolve) => resolve()));
  const panel = await openTransfers(user);
  expect(panel.getByText("Upload 12")).toBeVisible();
  expect(panel.getByText("Processed 12/12 files")).toBeVisible();
  expect(panel.getAllByText("Completed")).toHaveLength(12);
});

test("retries failed and unstarted files from a parallel folder upload in its original directory", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([project("Project"), project("Other")]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockRejectedValueOnce(new Error("interrupted"))
    .mockRejectedValueOnce(new Error("interrupted"))
    .mockImplementation(async (_, path) => {
      if (path === "Project/folder/c") throw { code: "drive_file_exists" };
    });
  const { container } = renderDrive();
  const nav = within(await screen.findByRole("complementary", { name: "All projects" }));
  await user.click(await nav.findByRole("button", { name: "Project" }));
  const files = Array.from("abcdefghijkl", (name) => {
    const file = new File([name], name);
    Object.defineProperty(file, "webkitRelativePath", { value: "folder/" + name });
    return file;
  });
  fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
  expect(await screen.findByRole("alert")).toHaveTextContent("folder/a");
  expect(upload).toHaveBeenCalledTimes(10);
  expect(screen.getAllByRole("progressbar")).toHaveLength(1);
  expect(screen.getByRole("progressbar", { name: "folder" })).toHaveAttribute("aria-valuenow", "58");
  expect(screen.queryByRole("button", { name: "Skip" })).toBeNull();
  await user.click(nav.getByRole("button", { name: "Other" }));

  await openTransfers(user);
  await user.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Project/folder/c");
  await user.click(await screen.findByRole("button", { name: "Skip" }));
  expect(await screen.findByText("Skipped 1")).toBeVisible();
  expect(upload.mock.calls.slice(10).map(([, path]) => path)).toEqual([
    "Project/folder/a",
    "Project/folder/b",
    "Project/folder/k",
    "Project/folder/l",
  ]);
});

test("cancels the current folder including its remaining files and continues other uploads", async () => {
  const user = userEvent.setup();
  mockProject([]);
  const upload = vi.mocked(uploadDriveFile).mockReset().mockResolvedValue(undefined);
  upload.mockImplementation((_drive, path, _file, signal, progress) => {
    if (path === "Target/keep.md") return Promise.resolve();
    progress(1);
    return new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason)));
  });
  const { container } = renderDrive(false);
  await screen.findByText("This directory is empty");
  const files = Array.from({ length: 12 }, (_, i) => {
    const file = new File(["aa"], i + ".txt");
    Object.defineProperty(file, "webkitRelativePath", { value: "Design/sub/" + file.name });
    return file;
  });
  fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
  await waitFor(() =>
    expect(screen.getByRole("progressbar", { name: "Design" })).toHaveAttribute("aria-valuenow", "41"),
  );
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  await user.upload(input, [new File(["x"], "skip.md"), new File(["y"], "keep.md")]);
  expect(screen.getAllByRole("progressbar")).toHaveLength(3);
  expect(upload).toHaveBeenCalledTimes(10);
  await user.click(screen.getByRole("button", { name: "Cancel transfer of skip.md" }));
  await user.click(screen.getByRole("button", { name: "Cancel transfer of Design" }));
  expect(upload.mock.calls.slice(0, 10).every(([, , , signal]) => signal.aborted)).toBe(true);
  expect(upload.mock.calls.map(([, path]) => path)).toEqual([
    ...files.slice(0, 10).map((f) => "Target/" + f.webkitRelativePath),
    "Target/keep.md",
  ]);
  expect(await screen.findByText("Upload 3")).toBeVisible();
  expect(screen.getAllByText("Canceled")).toHaveLength(2);
  expect(screen.getByText("Processed 14/14 files")).toBeVisible();
  expect(screen.getByText("Canceled · 13")).toBeVisible();
  expect(screen.getByRole("button", { name: "Transfers" })).not.toHaveAttribute("data-indicator");
  expect(screen.queryByRole("alert")).toBeNull();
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

test("keeps the empty transfer footer limited to the clear action on both tabs", async () => {
  const user = userEvent.setup();
  vi.mocked(listDriveFiles).mockResolvedValue([]);
  renderDrive();
  const panel = await openTransfers(user);
  for (const tab of ["Upload 0", "Download 0"]) {
    await user.click(panel.getByText(tab));
    const clear = panel.getByRole("button", { name: "Clear finished" });
    expect(clear).toBeDisabled();
    expect(clear.parentElement).toHaveTextContent(/^Clear finished$/);
  }
});

test("continues both queues outside Drive and keeps completed transfers removable across pages", async () => {
  const user = userEvent.setup();
  const directory = "Project & docs";
  const file = { ...documentFile, path: directory + "/notes.md" };
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path === directory ? [file] : [project(directory)]));
  let finishUpload!: () => void;
  let finishDownload!: () => void;
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockResolvedValue(undefined)
    .mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          finishUpload = resolve;
        }),
    );
  const download = mockAttachmentDownload()
    .mockReset()
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finishDownload = () => resolve({ filename: file.name, blob: new Blob(["notes"]) });
        }),
    );
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  const { container } = renderDrive(false, "/drive?dir=" + encodeURIComponent(directory));
  await screen.findByText(file.name);
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  await user.upload(input, [new File(["data"], "first.txt"), new File(["b"], "next.txt")]);
  await user.click(screen.getByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  await user.click(screen.getByRole("button", { name: "Hide transfers" }));
  await user.click(screen.getByRole("link", { name: "Agents" }));
  expect(screen.getByRole("heading", { name: "Agent overview" })).toBeVisible();
  expect(upload.mock.calls[0][3].aborted).toBe(false);
  expect(download.mock.calls[0][3].aborted).toBe(false);
  let panel = await openTransfers(user);
  act(() => download.mock.calls[0][4](5, 10));
  expect(panel.getByRole("progressbar", { name: file.name })).toHaveAttribute("aria-valuenow", "50");
  await user.click(panel.getByText("Upload 2"));
  act(() => upload.mock.calls[0][4](1, 4));
  expect(panel.getByRole("progressbar", { name: "first.txt" })).toHaveAttribute("aria-valuenow", "25");
  await act(async () => {
    finishUpload();
    finishDownload();
  });
  expect(upload.mock.calls.map(([, path]) => path)).toEqual([directory + "/first.txt", directory + "/next.txt"]);
  expect(click).toHaveBeenCalledTimes(1);
  expect(panel.getByText("Upload 2")).toBeVisible();
  expect(panel.queryByRole("button", { name: "Open folder" })).toBeNull();
  await user.click(panel.getByText("Download 1"));
  expect(panel.queryByRole("button", { name: "Open folder" })).toBeNull();
  await user.click(screen.getByRole("link", { name: "Drive" }));
  panel = await openTransfers(user);
  expect(panel.getByText("Completed")).toBeVisible();
  expect(screen.getAllByRole("region", { name: "Transfers" })).toHaveLength(1);
  await user.click(panel.getByRole("button", { name: `Remove ${file.name} from transfers` }));
  expect(panel.getByText("Download 0")).toBeVisible();
  expect(panel.getByText("Upload 2")).toBeVisible();
});

test("closing downloads outside Drive cancels active and queued downloads and keeps uploads", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockImplementation(() => new Promise(() => {}));
  let finish!: () => void;
  const download = mockAttachmentDownload()
    .mockReset()
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = () => resolve({ filename: "Project.zip", blob: new Blob(["archive"]) });
        }),
    )
    .mockResolvedValue({ filename: "notes.md", blob: new Blob(["notes"]) });
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  const { container } = renderDrive();
  await screen.findByText(documentFile.name);
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  await user.upload(input, new File(["data"], "upload.txt"));
  await user.click(screen.getByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  await user.click(screen.getByRole("link", { name: "Agents" }));
  await openTransfers(user);
  vi.spyOn(window, "confirm").mockReturnValue(true);
  await user.click(screen.getByRole("button", { name: "Cancel all downloads and clear download history" }));
  expect(download.mock.calls[0][3].aborted).toBe(true);
  expect(upload.mock.calls[0][3].aborted).toBe(false);
  await user.click(screen.getByRole("button", { name: "Transfers" }));
  expect(screen.getByText("Download 0")).toBeVisible();
  expect(screen.getByRole("progressbar", { name: "upload.txt" })).toBeVisible();
  await act(async () => finish());
  expect(download).toHaveBeenCalledTimes(1);
  expect(click).not.toHaveBeenCalled();
});

test("cancels a queued download outside Drive and clears active work when the account changes", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  const download = mockAttachmentDownload()
    .mockReset()
    .mockImplementation(() => new Promise(() => {}));
  const { rerender } = renderDrive();
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  await user.click(screen.getByRole("link", { name: "Agents" }));
  await openTransfers(user);
  await user.click(screen.getByRole("button", { name: "Cancel transfer of notes.md" }));
  await user.click(screen.getByRole("link", { name: "Drive" }));
  await openTransfers(user);
  expect(await screen.findByText("Canceled")).toBeVisible();
  expect(download).toHaveBeenCalledTimes(1);
  expect(download.mock.calls[0][3].aborted).toBe(false);
  rerender(workspace("/drive", "bob"));
  expect(download.mock.calls[0][3].aborted).toBe(true);
  expect(screen.queryByRole("region", { name: "Transfers" })).toBeNull();
});

test("keeps a preview download accessible inside the drawer and after navigation", async () => {
  const user = userEvent.setup();
  mockProject([documentFile]);
  vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response("# Notes"));
  const download = mockAttachmentDownload()
    .mockReset()
    .mockImplementation(() => new Promise(() => {}));
  renderDrive();
  await user.click(await screen.findByRole("button", { name: documentFile.name }));
  const drawer = within(await screen.findByRole("dialog", { name: documentFile.name }));
  await user.click(await drawer.findByRole("link", { name: "download" }));
  expect(await drawer.findByRole("region", { name: "Transfers" })).toBeVisible();
  await user.keyboard("{Escape}");
  expect(drawer.queryByRole("region", { name: "Transfers" })).toBeNull();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await user.click(screen.getByRole("link", { name: "Agents" }));
  await openTransfers(user);
  await user.click(screen.getByRole("button", { name: "Cancel transfer of notes.md" }));
  expect(download.mock.calls[0][3].aborted).toBe(true);
  expect(screen.getByText("Canceled")).toBeVisible();
});

test("reconciles the delete dialog with refreshed names and types before confirmation and between requests", async () => {
  const user = userEvent.setup();
  const other = { ...documentFile, name: "other.txt", path: "other.txt" };
  mockProject([projectFolder, documentFile, other]);
  const first = pauseRefresh();
  const remove = vi.mocked(deleteDriveEntry).mockReset().mockReturnValueOnce(first.pending);
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Delete" }));
  const dialog = within(screen.getByRole("dialog"));
  mockProject([{ ...projectFolder, is_dir: false }, documentFile, other]);
  fireEvent(window, new Event("focus"));
  await waitFor(() => expect(dialog.queryByText("Target/Project")).toBeNull());
  await user.click(dialog.getByRole("button", { name: "Delete" }));
  expect(remove.mock.calls).toEqual([[drive.drive_id, inProject(documentFile).path, false]]);
  mockProject([documentFile]);
  fireEvent(window, new Event("focus"));
  await waitFor(() => expect(dialog.queryByText("Target/other.txt")).toBeNull());
  await act(async () => first.resume());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(remove).toHaveBeenCalledTimes(1);
});

test("closes delete confirmation when all targets disappear", async () => {
  const user = userEvent.setup();
  mockProject([documentFile]);
  const remove = vi.mocked(deleteDriveEntry).mockReset();
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select notes.md" }));
  await user.click(screen.getByRole("button", { name: "Delete" }));
  expect(screen.getByRole("dialog")).toBeVisible();
  mockProject([]);
  fireEvent(window, new Event("focus"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(remove).not.toHaveBeenCalled();
});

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

test("tracks a direct download for the file row independently of the checked items", async () => {
  const user = userEvent.setup();
  const name = "notes + 进度#.md";
  const file = { ...documentFile, name, path: `Design/${name}` };
  const folder = { ...projectFolder, path: "Design/Project" };
  const direct = mockAttachmentDownload()
    .mockReset()
    .mockResolvedValue({ filename: name, blob: new Blob(["contents"]) });
  const clicked: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    clicked.push(this.download);
  });
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) =>
    path === "Design" ? [file, folder] : [project("Design")],
  );
  renderDrive(false, "/drive?dir=Design");

  await user.click(await screen.findByRole("checkbox", { name: "Select Project" }));
  await user.click(screen.getByRole("button", { name: `More actions for ${name}` }));
  await user.click(screen.getByRole("menuitem", { name: "Download" }));
  expect(direct).toHaveBeenCalledWith(
    drive.drive_id,
    "Design",
    [{ name, is_dir: false }],
    expect.any(AbortSignal),
    expect.any(Function),
  );
  expect(clicked).toEqual([name]);
  expect(await screen.findByText("Download 1")).toBeVisible();
  expect(screen.getByRole("checkbox", { name: "Select Project" })).toBeChecked();

  await user.click(screen.getByRole("button", { name: "More actions for Project" }));
  expect(screen.queryByRole("menuitem", { name: "Download" })).toBeNull();
  expect(screen.getByRole("menuitem", { name: "Delete" })).toBeVisible();
});

test("downloads a folder as one ZIP and retries just the failed item in a mixed selection", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  const download = mockAttachmentDownload()
    .mockReset()
    .mockRejectedValueOnce({ code: "drive_file_transfer_failed" })
    .mockResolvedValueOnce({ filename: "notes.md", blob: new Blob(["contents"]) })
    .mockResolvedValueOnce({ filename: "Project.zip", blob: new Blob(["archive"]) });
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
  expect(screen.getByText("Download 2")).toBeVisible();
  await user.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(download.mock.calls.map(([, , entries]) => entries)).toEqual([
    [{ name: projectFolder.name, is_dir: true }],
    [{ name: documentFile.name, is_dir: false }],
    [{ name: projectFolder.name, is_dir: true }],
  ]);
  expect(clicked).toEqual(["notes.md", "Project.zip"]);
  expect(screen.getByText("Download 2")).toBeVisible();
  expect(screen.getAllByText("Completed")).toHaveLength(2);
  const panel = within(screen.getByRole("region", { name: "Transfers" }));
  expect(panel.queryByRole("button", { name: "Open folder" })).toBeNull();
  expect(panel.queryByRole("button", { name: /Show in Finder|Open containing folder/ })).toBeNull();
  click.mockRestore();
  await user.click(screen.getByRole("button", { name: "Clear selection" }));
  expect(screen.queryByRole("button", { name: "Download" })).toBeNull();
  expect(screen.getAllByRole("checkbox").every((box) => box.getAttribute("aria-checked") === "false")).toBe(true);
});

test("reveals the exact saved copy in Finder and releases only the removed download records", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  vi.spyOn(navigator, "platform", "get").mockReturnValue("MacIntel");
  vi.mocked(downloadDriveEntries)
    .mockReset()
    .mockResolvedValueOnce({ filename: "Project.zip", blob: new Blob(["archive"]) })
    .mockResolvedValueOnce({ filename: "notes.md", blob: new Blob(["notes"]) });
  const driveDownload = vi
    .fn()
    .mockResolvedValue(undefined)
    .mockResolvedValueOnce({ id: "archive", filename: "Project (1).zip" })
    .mockResolvedValueOnce({ id: "notes", filename: "notes.md" });
  vi.mocked(vi.spyOn(platform, "getDesktopBridge"), { partial: true }).mockReturnValue({ driveDownload });
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  const panel = await openTransfers(user);
  expect(panel.getAllByRole("button", { name: "Show in Finder" })).toHaveLength(2);
  const archive = within(panel.getByText("Project (1).zip").closest("li")!);
  const reveal = archive.getByRole("button", { name: "Show in Finder" });
  driveDownload.mockRejectedValueOnce(new Error("missing"));
  await user.click(reveal);
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "reveal", id: "archive" });
  expect(archive.getByRole("alert")).toHaveTextContent("moved or deleted");
  expect(archive.getByText("Completed")).toBeVisible();
  await user.click(reveal);
  expect(archive.queryByRole("alert")).toBeNull();
  await user.click(archive.getByRole("button", { name: "Remove Project (1).zip from transfers" }));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "forget", id: "archive" });
  await user.click(panel.getByRole("button", { name: "Show in Finder" }));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "reveal", id: "notes" });
  await user.click(panel.getByRole("button", { name: "Clear download history" }));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "forget", id: "notes" });
  expect(downloadDriveEntries).toHaveBeenCalledTimes(2);
});

test("keeps the desktop reveal action across navigation and forgets the file on account change", async () => {
  const user = userEvent.setup();
  mockProject([documentFile]);
  vi.spyOn(navigator, "platform", "get").mockReturnValue("Win32");
  vi.mocked(downloadDriveEntries)
    .mockReset()
    .mockResolvedValue({ filename: "notes.md", blob: new Blob(["notes"]) });
  const driveDownload = vi
    .fn()
    .mockResolvedValue(undefined)
    .mockResolvedValueOnce({ id: "file", filename: "notes.md" });
  vi.mocked(vi.spyOn(platform, "getDesktopBridge"), { partial: true }).mockReturnValue({ driveDownload });
  const view = renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  await user.click(screen.getByRole("link", { name: "Agents" }));
  const panel = await openTransfers(user);
  await user.click(panel.getByRole("button", { name: "Open containing folder" }));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "reveal", id: "file" });
  view.rerender(workspace("/agents", "bob"));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "forget", id: "file" });
  expect(screen.queryByText("notes.md")).toBeNull();
});

test("keeps the file list and transfers interactive during a desktop save", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  vi.mocked(downloadDriveEntries)
    .mockReset()
    .mockResolvedValueOnce({ filename: "Project.zip", blob: new Blob(["archive"]) })
    .mockResolvedValueOnce({ filename: "notes.md", blob: new Blob(["notes"]) });
  let finish!: () => void;
  const driveDownload = vi
    .fn()
    .mockResolvedValue(undefined)
    .mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          finish = resolve;
        }),
    );
  vi.mocked(vi.spyOn(platform, "getDesktopBridge"), { partial: true }).mockReturnValue({ driveDownload });
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  let panel = within(await screen.findByRole("region", { name: "Transfers" }));
  expect(panel.getByText("Download 2")).toBeVisible();
  expect(driveDownload).toHaveBeenCalledWith({ action: "save", url: expect.any(String), filename: "Project.zip" });
  expect(panel.queryByRole("button", { name: /Show in Finder|Open containing folder/ })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Clear selection" }));
  expect(screen.getByRole("checkbox", { name: "Select all" })).not.toBeChecked();
  panel = await openTransfers(user);
  await user.click(panel.getByRole("button", { name: "Cancel transfer of Project" }));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "cancel", url: driveDownload.mock.calls[0][0].url });
  await act(async () => finish());
  expect(panel.getByText("Canceled")).toBeVisible();
  expect(panel.getByText("Download 2")).toBeVisible();
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "save", url: expect.any(String), filename: "notes.md" });
  expect(panel.queryByRole("button", { name: /Show in Finder|Open containing folder/ })).toBeNull();
  expect(click).not.toHaveBeenCalled();
});

test("closing downloads stops a desktop save, clears failed items and allows an immediate restart", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  vi.mocked(downloadDriveEntries)
    .mockReset()
    .mockRejectedValueOnce({ code: "drive_file_transfer_failed" })
    .mockResolvedValue({ filename: "notes.md", blob: new Blob(["notes"]) });
  const driveDownload = vi
    .fn()
    .mockResolvedValue(undefined)
    .mockReturnValueOnce(new Promise(() => {}));
  vi.mocked(vi.spyOn(platform, "getDesktopBridge"), { partial: true }).mockReturnValue({ driveDownload });
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  expect(await screen.findByRole("alert")).toBeVisible();
  vi.spyOn(window, "confirm").mockReturnValue(true);
  await user.click(screen.getByRole("button", { name: "Cancel all downloads and clear download history" }));
  expect(driveDownload).toHaveBeenLastCalledWith({ action: "cancel", url: driveDownload.mock.calls[0][0].url });
  expect(screen.getByRole("button", { name: "Transfers" })).toHaveAttribute("aria-expanded", "false");
  await user.click(screen.getByRole("checkbox", { name: "Select Project" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  expect(await screen.findByText("Download 1")).toBeVisible();
});

test("keeps progress while collapsed and never saves a canceled download, even if its response arrives late", async () => {
  const user = userEvent.setup();
  mockProject([documentFile, projectFolder]);
  const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  let finish!: () => void;
  const download = mockAttachmentDownload()
    .mockReset()
    .mockImplementationOnce((_drive, _path, _entries, _signal, progress) => {
      progress(3, 10);
      return new Promise((resolve) => {
        finish = () => resolve({ filename: "notes.md", blob: new Blob(["contents"]) });
      });
    })
    .mockResolvedValueOnce({ filename: "Project.zip", blob: new Blob(["archive"]) });
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select notes.md" }));
  await user.click(screen.getByRole("checkbox", { name: "Select Project" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  let panel = within(await screen.findByRole("region", { name: "Transfers" }));
  expect(panel.getByRole("progressbar", { name: "notes.md" })).toHaveAttribute("aria-valuenow", "30");
  await user.click(screen.getByRole("button", { name: "Transfers" }));
  expect(screen.queryByRole("progressbar")).toBeNull();
  panel = await openTransfers(user);
  expect(panel.getByRole("progressbar", { name: "notes.md" })).toHaveAttribute("aria-valuenow", "30");
  await user.click(panel.getByRole("button", { name: "Cancel transfer of notes.md" }));
  expect(download.mock.calls[0][3].aborted).toBe(true);
  await act(async () => finish());
  expect(panel.getByText("Download 2")).toBeVisible();
  expect(panel.getByText("Canceled")).toBeVisible();
  expect(click).toHaveBeenCalledTimes(1);
  expect(click.mock.contexts[0]).toHaveProperty("download", "Project.zip");
  await user.click(panel.getByRole("button", { name: "Clear download history" }));
  expect(screen.queryByRole("region", { name: "Transfers" })).toBeNull();
  expect(screen.getByRole("button", { name: "Transfers" })).toHaveAttribute("aria-expanded", "false");
});

test("requests the checked type and requires reselection if it changes during download", async () => {
  const user = userEvent.setup();
  let entry = documentFile;
  vi.mocked(listDriveFiles).mockImplementation(async (_, path) => (path ? [inProject(entry)] : [project("Target")]));
  const download = mockAttachmentDownload().mockReset().mockRejectedValue({
    code: "drive_download_type_changed",
    filePath: documentFile.name,
  });
  renderDrive(false);
  const checkbox = await screen.findByRole("checkbox", { name: "Select notes.md" });
  await user.click(checkbox);
  entry = { ...documentFile, is_dir: true };
  vi.mocked(listDriveFiles).mockClear();
  await user.click(screen.getByRole("button", { name: "Download" }));
  expect(download).toHaveBeenCalledWith(
    drive.drive_id,
    "Target",
    [{ name: documentFile.name, is_dir: false }],
    expect.any(AbortSignal),
    expect.any(Function),
  );
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("“notes.md” changed type. Select it again.");
  expect(within(alert).queryByRole("button")).toBeNull();
  expect(listDriveFiles).toHaveBeenCalledWith(drive.drive_id, "Target", expect.any(AbortSignal));
  expect(screen.queryByRole("button", { name: "Download" })).not.toBeInTheDocument();
  await user.click(await screen.findByRole("checkbox", { name: "Select notes.md" }));
  await user.click(screen.getByRole("button", { name: "Download" }));
  expect(download).toHaveBeenLastCalledWith(
    drive.drive_id,
    "Target",
    [{ name: documentFile.name, is_dir: true }],
    expect.any(AbortSignal),
    expect.any(Function),
  );
});

test("keeps an active upload when hidden and offers a copy for a later version", async () => {
  const user = userEvent.setup();
  mockProject([]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockImplementation(() => new Promise(() => {}));
  const { container } = renderDrive(false);
  await screen.findByText("This directory is empty");
  const input = container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!;
  await user.upload(input, new File(["old"], "proposal.pdf"));
  await user.click(screen.getByRole("button", { name: "Hide transfers" }));
  expect(upload.mock.calls[0][3].aborted).toBe(false);
  await user.upload(input, new File(["new version"], "proposal.pdf"));
  expect(await screen.findByRole("alert")).toHaveTextContent("proposal.pdf");
  expect(upload).toHaveBeenCalledTimes(1);
  await user.click(screen.getByRole("button", { name: "Upload a copy" }));
  expect(upload.mock.calls[1][1]).toBe("Target/proposal (1).pdf");
  expect(upload.mock.calls[1][2].size).toBe(11);
});
test("groups file conflicts without overwriting folders or blocking later files", async () => {
  const user = userEvent.setup();
  mockProject([]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockImplementation(async (_, path, _f, _s, _p, action) => {
      if (path.endsWith("/2")) throw { code: "drive_upload_folder_exists" };
      if (!action && ["Target/d/0", "Target/d/1"].includes(path)) throw { code: "drive_file_exists" };
    });
  const { container } = renderDrive(false);
  await screen.findByText("This directory is empty");
  const files = Array.from({ length: 12 }, (_, i) =>
    Object.defineProperty(new File(["x"], String(i)), "webkitRelativePath", { value: "d/" + i }),
  );
  fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
  await user.click(await screen.findByRole("checkbox", { name: /Apply to 2/ }));
  expect(upload).toHaveBeenCalledTimes(12);
  const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValue(true);
  await user.click(screen.getByRole("button", { name: "Overwrite" }));
  expect(confirm).toHaveBeenCalledOnce();
  expect(upload).toHaveBeenCalledTimes(12);
  await user.click(screen.getByRole("button", { name: "Overwrite" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("d/2");
  expect(upload.mock.calls.slice(12).map((c) => c[1])).toEqual(["Target/d/0", "Target/d/1"]);
  expect(screen.queryByRole("button", { name: "Overwrite" })).toBeNull();
});
test("retries only failed uploads and leaves conflicts pending", async () => {
  const user = userEvent.setup();
  mockProject([]);
  const upload = vi
    .mocked(uploadDriveFile)
    .mockReset()
    .mockRejectedValueOnce(new Error("offline"))
    .mockRejectedValueOnce({ code: "drive_file_exists" })
    .mockResolvedValue(undefined);
  const { container } = renderDrive(false);
  await screen.findByText("This directory is empty");
  await user.upload(
    container.querySelector<HTMLInputElement>('input[type="file"]:not([webkitdirectory])')!,
    ["a", "b", "c"].map((n) => new File(["x"], n)),
  );
  await user.click(await screen.findByRole("button", { name: "Retry failed (1)" }));
  expect(upload.mock.calls.map((c) => c[1])).toEqual(["Target/a", "Target/b", "Target/c", "Target/a"]);
  expect(screen.getByText("Action needed")).toBeVisible();
});

describe("Drive display options", () => {
  const hiddenFolder = { ...projectFolder, name: ".config", path: ".config" };
  const hiddenFile = { ...documentFile, name: "._sample.txt", path: "._sample.txt" };
  const label = "Show hidden files and folders";
  const toggle = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole("button", { name: /^(Sort and display|Display options)$/ }));
    await user.click(await screen.findByRole("menuitemcheckbox", { name: label }));
  };
  afterEach(() => localStorage.clear());

  test("offers only display options during search and keeps the directory sort", async () => {
    const user = userEvent.setup();
    mockProject([documentFile]);
    vi.mocked(searchDriveFiles).mockResolvedValue({ status: "ready", entries: [] });
    renderDrive(false);
    await user.click(await screen.findByRole("button", { name: "Name" }));
    const input = screen.getByRole("searchbox");
    await user.type(input, "notes");
    await user.click(await screen.findByRole("button", { name: "Display options" }));
    const items = await screen.findAllByRole("menuitemcheckbox");
    expect(items).toHaveLength(1);
    expect(items[0]).toHaveAccessibleName(label);
    await user.click(items[0]);
    await user.clear(input);
    await user.click(screen.getByRole("button", { name: "Sort and display" }));
    for (const name of ["Name", "Ascending", label]) {
      expect(await screen.findByRole("menuitemcheckbox", { name })).toBeChecked();
    }
  });

  test.each(["pending", "failed"])("clears hidden search selections while the parent listing is %s", async (state) => {
    const user = userEvent.setup();
    const listing = pauseRefresh();
    const file = { ...hiddenFile, path: "Target/" + hiddenFile.name };
    vi.mocked(listDriveFiles).mockImplementation(async (_, dir) => {
      if (!dir) return [project("Target")];
      if (state === "failed") throw new Error("offline");
      await listing.pending;
      return [file];
    });
    vi.mocked(searchDriveFiles).mockResolvedValue({ status: "ready", entries: [{ path: file.path, is_dir: false }] });
    vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response("sample"));
    renderDrive(false);
    const input = await screen.findByRole("searchbox");
    await toggle(user);
    await user.type(input, "sample");
    await user.click(await screen.findByRole("button", { name: file.path }));
    await screen.findByRole("dialog", { name: file.name });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await toggle(user);
    expect(screen.queryByText("1 selected")).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Download" })).toBeNull();
    await toggle(user);
    if (state === "failed") {
      mockProject([file]);
      fireEvent(window, new Event("focus"));
    } else await act(async () => listing.resume());
    expect(await screen.findByRole("checkbox", { name: "Select " + file.name })).not.toBeChecked();
  });

  test("applies visibility to projects, select all and search including hidden ancestors", async () => {
    const user = userEvent.setup();
    vi.mocked(listDriveFiles).mockImplementation(async (_, dir) =>
      dir ? [documentFile, hiddenFile, hiddenFolder].map(inProject) : [project("Target"), hiddenFolder],
    );
    const search = vi.mocked(searchDriveFiles).mockResolvedValue({
      status: "ready",
      entries: [
        { path: ".config/notes.md", is_dir: false },
        { path: "docs/._notes", is_dir: false },
        { path: "docs/notes.md", is_dir: false },
      ],
    });
    renderDrive(false);
    const all = await screen.findByRole("checkbox", { name: "Select all" });
    const projects = within(screen.getByRole("complementary", { name: "All projects" }));
    expect(screen.queryByText(hiddenFile.name)).toBeNull();
    expect(projects.queryByText(".config")).toBeNull();
    await user.click(all);
    expect(screen.getByText("1 selected")).toBeVisible();
    await toggle(user);
    expect(projects.getByText(".config")).toBeVisible();
    expect(screen.getByText(hiddenFile.name).closest("tr")).toHaveAttribute("data-hidden-item", "true");
    await user.click(all);
    expect(screen.getByText("3 selected")).toBeVisible();
    await toggle(user);
    expect(screen.getByText("1 selected")).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "Select notes.md" })).toBeChecked();
    expect(all).toBeChecked();
    await toggle(user);
    expect(screen.getByRole("checkbox", { name: "Select ._sample.txt" })).not.toBeChecked();
    const input = screen.getByRole("searchbox");
    await user.type(input, "notes");
    expect(await screen.findByText(".config/notes.md")).toBeVisible();
    expect(search).toHaveBeenLastCalledWith(drive.drive_id, "notes", 0, expect.any(AbortSignal), false);
    await toggle(user);
    expect(await screen.findByText("docs/notes.md")).toBeVisible();
    expect(search).toHaveBeenLastCalledWith(drive.drive_id, "notes", 0, expect.any(AbortSignal), true);
    expect(screen.queryByText(".config/notes.md")).toBeNull();
    expect(screen.queryByText("docs/._notes")).toBeNull();
    await user.clear(input);
    expect(screen.queryByText(hiddenFile.name)).toBeNull();
    expect(screen.getByRole("checkbox", { name: "Select notes.md" })).not.toBeChecked();
  });
  test("toggles hidden items using the platform shortcut outside text inputs", async () => {
    mockProject([hiddenFile]);
    renderDrive(false);
    const search = await screen.findByRole("searchbox");
    const shortcut = navigator.platform.startsWith("Mac")
      ? { metaKey: true, shiftKey: true, code: "Period" }
      : { ctrlKey: true, code: "KeyH" };
    fireEvent.keyDown(search, shortcut);
    expect(screen.queryByText(hiddenFile.name)).toBeNull();
    fireEvent.keyDown(window, shortcut);
    expect(await screen.findByText(hiddenFile.name)).toBeVisible();
  });
  test("keeps visibility per account and offers a way back inside a hidden directory", async () => {
    const user = userEvent.setup();
    vi.mocked(listDriveFiles).mockImplementation(async (_, dir) =>
      dir ? [{ ...documentFile, path: ".config/notes.md" }] : [hiddenFolder],
    );
    const view = renderDrive(false, "/drive?dir=.config");
    await user.click(await screen.findByRole("button", { name: label }));
    expect(screen.getByText(documentFile.name)).toBeVisible();
    view.unmount();
    const second = renderDrive(false);
    expect(await screen.findByRole("button", { name: ".config" })).toBeVisible();
    second.rerender(workspace("/drive", "bob"));
    expect(await screen.findByText("This folder contains only hidden items.")).toBeVisible();
    expect(screen.queryByRole("button", { name: ".config" })).toBeNull();
  });
});
test("removes missing and replaced selections after a successful refresh and keeps unaffected entries", async () => {
  const user = userEvent.setup();
  const other = { ...documentFile, name: "other.txt", path: "other.txt" };
  const list = mockProject([documentFile, projectFolder, other]);
  renderDrive(false);
  await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
  expect(screen.getByText("3 selected")).toBeVisible();
  list.mockRejectedValue(new Error("offline"));
  fireEvent(window, new Event("focus"));
  await screen.findByRole("alert");
  expect(screen.getByText("3 selected")).toBeVisible();
  mockProject([{ ...documentFile, is_dir: true }, other]);
  fireEvent(window, new Event("focus"));
  expect(await screen.findByText("1 selected")).toBeVisible();
  expect(screen.queryByText("Project")).toBeNull();
  expect(screen.getByRole("checkbox", { name: "Select notes.md" })).not.toBeChecked();
  expect(screen.getByRole("checkbox", { name: "Select other.txt" })).toBeChecked();
});
test("maintains the bottom of a scrolled list when a refresh warning reduces its height", async () => {
  const list = mockProject([documentFile]);
  renderDrive(false);
  await screen.findByRole("checkbox", { name: "Select notes.md" });
  const viewport = screen.getByRole("table").parentElement!;
  Object.defineProperties(viewport, {
    scrollHeight: { value: 750 },
    clientHeight: { get: () => (document.querySelector("[role=alert]") ? 250 : 300) },
  });
  viewport.scrollTop = 450;
  fireEvent.scroll(viewport);
  list.mockRejectedValue(new Error("offline"));
  fireEvent(window, new Event("focus"));
  await screen.findByRole("alert");
  expect(viewport.scrollTop).toBeGreaterThanOrEqual(500);
  mockProject([documentFile]);
  fireEvent(window, new Event("focus"));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  viewport.scrollTop = 65;
  fireEvent.scroll(viewport);
  list.mockRejectedValue(new Error("offline"));
  fireEvent(window, new Event("focus"));
  await screen.findByRole("alert");
  expect(viewport.scrollTop).toBe(65);
});
test("opens floating chat from the workspace outside the drive projects sidebar", async () => {
  const user = userEvent.setup();
  const onOpenChange = vi.fn();
  vi.mocked(getPersonalDrive).mockResolvedValue(drive);
  mockProject([documentFile]);
  render(workspace("/drive", drive.user_id, onOpenChange), { wrapper: createQueryWrapper().wrapper });
  const sidebar = await screen.findByRole("complementary", { name: "All projects" });
  const launcher = screen.getByRole("button", { name: "Open floating chat" });
  expect(sidebar).not.toContainElement(launcher);
  await user.click(launcher);
  expect(onOpenChange).toHaveBeenCalledWith(true);
  await user.click(await screen.findByRole("button", { name: "More actions for notes.md" }));
  expect(screen.getByRole("menuitem", { name: "Download" })).toBeVisible();
});
test("opens the empty transfer list and dismisses it by Escape, outside click and the trigger", async () => {
  const user = userEvent.setup();
  mockProject([]);
  renderDrive(false);
  const open = await screen.findByRole("button", { name: "Transfers" });
  expect(open).not.toHaveAttribute("data-indicator");
  await user.click(open);
  expect(screen.getByText("No uploads yet")).toBeVisible();
  await user.keyboard("{Escape}");
  expect(open).toHaveAttribute("aria-expanded", "false");
  await user.click(open);
  await user.click(screen.getByRole("searchbox"));
  expect(open).toHaveAttribute("aria-expanded", "false");
  await user.click(open);
  await user.click(open);
  expect(open).toHaveAttribute("aria-expanded", "false");
});

describe("folder picker uploads", () => {
  afterEach(() => vi.unstubAllGlobals());
  function folder(name: string, children: unknown[] = []) {
    return {
      name,
      kind: "directory",
      async *values() {
        yield* children;
      },
    };
  }
  async function selectFolder(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await screen.findByRole("button", { name: "Upload" }));
    await user.click(await screen.findByRole("menuitem", { name: "Upload folder" }));
  }
  test("creates empty trees, including pure empty roots, and sends only real files", async () => {
    const user = userEvent.setup();
    mockProject([]);
    const ensure = vi.mocked(ensureDriveDirectory).mockReset().mockResolvedValue(undefined);
    const upload = vi.mocked(uploadDriveFile).mockReset().mockResolvedValue(undefined);
    const file = new File(["ok"], "a.txt");
    vi.stubGlobal(
      "showDirectoryPicker",
      vi
        .fn()
        .mockResolvedValueOnce(folder("empty"))
        .mockResolvedValueOnce(
          folder("project", [
            folder("nested", [folder("empty")]),
            { kind: "file", name: file.name, getFile: async () => file },
          ]),
        ),
    );
    renderDrive(false, "/drive?dir=Target");
    await selectFolder(user);
    expect(await screen.findByText("Processed 1/1 items")).toBeVisible();
    await selectFolder(user);
    expect(await screen.findByText("Processed 3/3 items")).toBeVisible();
    expect(ensure.mock.calls.map((call) => call[1])).toEqual(["Target/empty", "Target/project/nested/empty"]);
    expect(upload).toHaveBeenCalledTimes(1);
    expect(upload.mock.calls[0][1]).toBe("Target/project/a.txt");
    expect(upload.mock.calls[0][2].size).toBe(2);
  });
  test("discards a directory selection that resolves after an account switch", async () => {
    const user = userEvent.setup();
    const ensure = vi.mocked(ensureDriveDirectory).mockReset();
    mockProject([]);
    let resolveSelection!: (value: ReturnType<typeof folder>) => void;
    const picker = vi.fn(
      () =>
        new Promise<ReturnType<typeof folder>>((resolve) => {
          resolveSelection = resolve;
        }),
    );
    vi.stubGlobal("showDirectoryPicker", picker);
    const view = renderDrive(false);
    await selectFolder(user);
    expect(picker).toHaveBeenCalledTimes(1);
    view.rerender(workspace("/drive", "bob"));
    await act(async () => resolveSelection(folder("old-account")));
    expect(ensure).not.toHaveBeenCalled();
    expect(screen.queryByRole("region", { name: "Transfers" })).toBeNull();
  });
  test.each(["switch back", "unmount", "navigate"])(
    "scopes folder enumeration to the transfer session on %s",
    async (action) => {
      const user = userEvent.setup();
      const ensure = vi.mocked(ensureDriveDirectory).mockReset().mockResolvedValue(undefined);
      const upload = vi.mocked(uploadDriveFile).mockReset().mockResolvedValue(undefined);
      mockProject([]);
      const pause = pauseRefresh();
      const getFile = vi.fn(async () => new File(["text"], "notes.md"));
      vi.stubGlobal("showDirectoryPicker", async () => ({
        ...folder("project"),
        async *values() {
          await pause.pending;
          yield folder("empty");
          yield { kind: "file", name: "notes.md", getFile };
        },
      }));
      const view = renderDrive(false);
      await selectFolder(user);
      if (action === "unmount") view.unmount();
      else if (action === "switch back") {
        view.rerender(workspace("/drive", "bob"));
        view.rerender(workspace("/drive"));
      } else await user.click(screen.getByRole("link", { name: "Agents" }));
      await act(async () => pause.resume());
      const count = action === "navigate" ? 1 : 0;
      expect(getFile).toHaveBeenCalledTimes(count);
      expect(ensure).toHaveBeenCalledTimes(count);
      expect(upload).toHaveBeenCalledTimes(count);
    },
  );
  test("reports the blocking parent and offers no leaf conflict actions", async () => {
    const user = userEvent.setup();
    mockProject([]);
    const ensure = vi
      .mocked(ensureDriveDirectory)
      .mockReset()
      .mockRejectedValue({ code: "drive_upload_parent_file", filePath: "Target/project" });
    vi.stubGlobal("showDirectoryPicker", vi.fn().mockResolvedValue(folder("project", [folder("leaf")])));
    renderDrive(false, "/drive?dir=Target");
    await selectFolder(user);
    const failure = await screen.findByRole("alert");
    expect(failure).toHaveTextContent("A file already occupies “Target/project”");
    expect(screen.queryByRole("button", { name: "Overwrite" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Keep both" })).toBeNull();
    expect(ensure).toHaveBeenCalledTimes(1);
  });
  test("counts skipped and successful files once in a mixed folder", async () => {
    const user = userEvent.setup();
    mockProject([]);
    const upload = vi
      .mocked(uploadDriveFile)
      .mockReset()
      .mockRejectedValueOnce({ code: "drive_file_exists" })
      .mockRejectedValueOnce({ code: "drive_file_exists" })
      .mockResolvedValue(undefined);
    const { container } = renderDrive(false);
    await screen.findByText("This directory is empty");
    const files = ["one", "two", "three"].map((name) =>
      Object.defineProperty(new File(["x"], name), "webkitRelativePath", { value: "Batch/" + name }),
    );
    fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
    const trigger = screen.getByRole("button", { name: "Transfers" });
    await user.click(await screen.findByRole("checkbox", { name: "Apply to 2 matching conflicts in this batch" }));
    expect(trigger).toHaveAttribute("data-indicator", "attention");
    await user.click(screen.getByRole("button", { name: "Skip" }));
    expect(await screen.findByText("Skipped 2")).toBeVisible();
    expect(screen.getByText("Processed 3/3 files")).toBeVisible();
    expect(screen.getByText("Upload 1")).toBeVisible();
    expect(trigger).not.toHaveAttribute("data-indicator");
    expect(upload).toHaveBeenCalledTimes(3);
    await user.click(screen.getByRole("button", { name: "Clear finished" }));
    expect(screen.getByText("No uploads yet")).toBeVisible();
  });
});

test("never enables deletion of a cached file from another site while its directory is unavailable", async () => {
  const user = userEvent.setup();
  vi.mocked(getPersonalDrive).mockResolvedValue(drive);
  mockProject([documentFile]);
  const site = (url: string) => workspace("/drive", drive.user_id, undefined, url);
  const view = render(site("https://first.example"), { wrapper: createQueryWrapper().wrapper });
  await user.click(await screen.findByRole("checkbox", { name: "Select notes.md" }));
  expect(screen.getByRole("button", { name: "Delete" })).toBeEnabled();
  const gate = pauseRefresh();
  vi.mocked(listDriveFiles)
    .mockClear()
    .mockImplementation(async () => {
      await gate.pending;
      throw new Error("Offline");
    });
  view.rerender(site("https://second.example"));
  await waitFor(() => expect(listDriveFiles).toHaveBeenCalled());
  expect(screen.queryByText("notes.md")).toBeNull();
  expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
  gate.resume();
  await screen.findByRole("alert");
  expect(screen.queryByText("notes.md")).toBeNull();
  expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
});

describe("resumable drive downloads", () => {
  const size = downloadAPI.downloadPartSize;
  const info = { size: size + 3, prepared: 0, preparing: false, version: "a".repeat(64) };
  function waiting(signal: AbortSignal) {
    return new Promise<ArrayBuffer>((_, reject) =>
      signal.addEventListener("abort", () => reject(signal.reason), { once: true }),
    );
  }
  const saved = { id: "receipt", filename: "notes.md" };
  function setup() {
    vi.stubGlobal("crypto", webcrypto);
    const driveDownloadPart = vi.fn(async ({ action }: { action: string }) =>
      action === "publish" ? saved : undefined,
    );
    const driveDownload = vi.fn().mockResolvedValue(undefined);
    vi.mocked(vi.spyOn(platform, "getDesktopBridge"), { partial: true }).mockReturnValue({
      driveDownload,
      driveDownloadPart,
    });
    const start = vi.spyOn(downloadAPI, "startDownload").mockResolvedValue(info);
    const part = vi
      .spyOn(downloadAPI, "readDownloadPart")
      .mockImplementation((_s, _n, _size, signal) => waiting(signal));
    const release = vi.spyOn(downloadAPI, "releaseDownload").mockResolvedValue(undefined);
    return { driveDownloadPart, driveDownload, part, start, release };
  }
  afterEach(() => {
    vi.unstubAllGlobals();
    for (const key of Object.keys(localStorage))
      if (key.startsWith(DRIVE_DOWNLOAD_PREFIX)) localStorage.removeItem(key);
  });

  test("shows live bytes before the first range finishes and resumes a paused prefix after restart", async () => {
    const user = userEvent.setup();
    const { part, start, driveDownloadPart } = setup();
    start.mockResolvedValue({ ...info, size: 242099799 });
    mockProject([documentFile]);
    const first = renderDrive();
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const panel = await openTransfers(user);
    await waitFor(() => expect(part).toHaveBeenCalledTimes(1));
    const bar = panel.getByRole("progressbar", { name: "notes.md" });
    expect(bar).not.toHaveAttribute("aria-valuenow");
    expect(panel.getByText("230.9 MiB")).toBeVisible();
    const report = part.mock.calls[0][4]!;
    act(() => report(new Uint8Array(65536)));
    expect(panel.getByText("<0.1%")).toBeVisible();
    expect(panel.getByText("64 KiB / 230.9 MiB")).toBeVisible();
    expect(Number(bar.getAttribute("aria-valuenow"))).toBeGreaterThan(0);
    const prefix = new Uint8Array(1024 * 1024).fill(2);
    act(() => report(prefix));
    expect(panel.getByText("0.4%")).toBeVisible();
    expect(panel.getByText("1 MiB / 230.9 MiB")).toBeVisible();
    expect(driveDownloadPart).not.toHaveBeenCalled();
    await user.click(panel.getByRole("button", { name: "Pause download of notes.md" }));
    const record = () =>
      JSON.parse(localStorage.getItem(Object.keys(localStorage).find((k) => k.startsWith(DRIVE_DOWNLOAD_PREFIX))!)!);
    await waitFor(() => expect(record().offset).toBe(prefix.length));
    expect(record().lengths).toEqual([prefix.length]);
    expect(driveDownloadPart).toHaveBeenCalledWith(
      expect.objectContaining({ action: "write", offset: 0, bytes: prefix.buffer }),
    );
    act(() => report(new Uint8Array(2 * prefix.length)));
    expect(panel.getByText("1 MiB / 230.9 MiB")).toBeVisible();
    first.unmount();
    renderDrive();
    await screen.findByRole("checkbox", { name: "Select all" });
    const next = await openTransfers(user);
    await user.click(await next.findByRole("button", { name: "Resume download of notes.md" }));
    await waitFor(() => expect(part).toHaveBeenCalledTimes(2));
    expect(part.mock.calls[1][1]).toBe(prefix.length);
    act(() => part.mock.calls[1][4]?.(new Uint8Array(512 * 1024)));
    expect(next.getByText("1.5 MiB / 230.9 MiB")).toBeVisible();
    expect(next.getByText("0.6%")).toBeVisible();
  });

  test("reports a rejected partial write without counting unconfirmed bytes", async () => {
    const user = userEvent.setup();
    const { part, driveDownloadPart } = setup();
    driveDownloadPart.mockRejectedValueOnce(new Error("full"));
    mockProject([documentFile]);
    renderDrive();
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const panel = await openTransfers(user);
    await waitFor(() => expect(part).toHaveBeenCalledTimes(1));
    act(() => part.mock.calls[0][4]?.(new Uint8Array(65536)));
    await user.click(panel.getByRole("button", { name: "Pause download of notes.md" }));
    expect(await panel.findByRole("alert")).toBeVisible();
    expect(panel.getByText("0 B / 8 MiB")).toBeVisible();
    expect(panel.getByRole("button", { name: "Retry" })).toBeEnabled();
  });
  test("retains completed parts in the current tab when private storage is unavailable", async () => {
    const user = userEvent.setup();
    const { part } = setup();
    vi.mocked(platform.getDesktopBridge).mockReturnValue(null);
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const write = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:test");
    part
      .mockResolvedValueOnce(new ArrayBuffer(size))
      .mockImplementationOnce((_s, _n, _size, signal) => waiting(signal))
      .mockResolvedValueOnce(new ArrayBuffer(3));
    mockProject([documentFile]);
    renderDrive();
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const panel = await openTransfers(user);
    await waitFor(() => expect(part).toHaveBeenCalledTimes(2));
    await user.click(panel.getByRole("button", { name: "Pause download of notes.md" }));
    expect(Object.keys(localStorage).some((k) => k.startsWith(DRIVE_DOWNLOAD_PREFIX))).toBe(false);
    await user.click(panel.getByRole("button", { name: "Resume download of notes.md" }));
    expect(await panel.findByText("Completed")).toBeVisible();
    expect(write.mock.calls.at(-1)?.[0]).toHaveProperty("size", size + 3);
    expect(part.mock.calls.map((c) => c[1])).toEqual([0, size, size]);
  });
  test("resumes after a restart from persisted bytes, keeps manual pause private to the account and reveals the result", async () => {
    const user = userEvent.setup();
    const { part, start, release, driveDownloadPart, driveDownload } = setup();
    part
      .mockResolvedValueOnce(new ArrayBuffer(size))
      .mockImplementationOnce((_s, _n, _size, signal) => waiting(signal))
      .mockResolvedValueOnce(new ArrayBuffer(3));
    mockProject([documentFile]);
    const first = renderDrive();
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const panel = await openTransfers(user);
    await waitFor(() => expect(part).toHaveBeenCalledTimes(2));
    await user.click(panel.getByRole("button", { name: "Pause download of notes.md" }));
    expect(part.mock.calls[1][3].aborted).toBe(true);
    expect(panel.queryByText("Paused")).toBeNull();
    expect(panel.getByRole("progressbar")).toHaveAttribute("aria-valuetext", "99.9% Paused");
    expect(panel.getByRole("button", { name: "Clear finished" })).toBeDisabled();
    expect(release).not.toHaveBeenCalled();
    // Reopen a checkpoint written by the build that only saved whole ranges.
    const key = Object.keys(localStorage).find((k) => k.startsWith(DRIVE_DOWNLOAD_PREFIX))!;
    const record = JSON.parse(localStorage.getItem(key)!);
    delete record.lengths;
    localStorage.setItem(key, JSON.stringify(record));
    first.rerender(workspace("/drive", "bob"));
    expect((await openTransfers(user)).getByText("Download 0")).toBeVisible();
    first.unmount();
    renderDrive();
    await screen.findByRole("checkbox", { name: "Select all" });
    const next = await openTransfers(user);
    expect(start).toHaveBeenCalledTimes(1);
    await user.click(next.getByRole("button", { name: "Resume download of notes.md" }));
    expect(await next.findByText("Completed")).toBeVisible();
    expect(start.mock.calls[1][0].id).toBe(start.mock.calls[0][0].id);
    expect(part.mock.calls.map((c) => c[1])).toEqual([0, size, size]);
    expect(driveDownloadPart.mock.calls.map((c) => c[0].action)).toEqual(["write", "write", "publish"]);
    await user.click(next.getByRole("button", { name: /Show in Finder|Open containing folder/ }));
    expect(driveDownload).toHaveBeenCalledWith({ action: "reveal", id: saved.id });
    expect(release).toHaveBeenCalledTimes(1);
  });
  test("restores paused uploads and downloads together and resumes each independently", async () => {
    const user = userEvent.setup();
    const { part, start } = setup();
    start.mockResolvedValue({ ...info, size: 3 });
    const send = vi
      .mocked(uploadDriveFile)
      .mockReset()
      .mockImplementationOnce(
        (_id, _path, _file, signal) =>
          new Promise<never>((_, reject) => signal.addEventListener("abort", () => reject(signal.reason))),
      )
      .mockResolvedValue(undefined);
    const source = new File(["new"], "draft.txt", { lastModified: 1000 });
    mockProject([documentFile]);
    const first = renderDrive();
    await screen.findByRole("checkbox", { name: "Select all" });
    await user.upload(first.container.querySelector<HTMLInputElement>("input[type=file]")!, source);
    const panel = await openTransfers(user);
    await user.click(panel.getByRole("button", { name: "Pause upload of draft.txt" }));
    await user.click(panel.getByRole("button", { name: "Hide transfers" }));
    await user.click(screen.getByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const active = await openTransfers(user);
    await user.click(active.getByRole("button", { name: "Pause download of notes.md" }));
    first.unmount();

    renderDrive();
    await screen.findByRole("checkbox", { name: "Select all" });
    const restored = await openTransfers(user);
    expect(restored.getByText("Upload 1")).toBeVisible();
    await user.click(restored.getByText("Download 1"));
    expect(start).toHaveBeenCalledTimes(1);
    part.mockResolvedValueOnce(new ArrayBuffer(3));
    await user.click(restored.getByRole("button", { name: "Resume download of notes.md" }));
    expect(await restored.findByText("Completed")).toBeVisible();
    expect(send).toHaveBeenCalledTimes(1);
    await user.click(restored.getByText("Upload 1"));
    expect(restored.getByText("Reselect original file")).toBeVisible();
    await user.upload(restored.getByRole("listitem").querySelector("input")!, source);
    expect(await restored.findByText("Completed")).toBeVisible();
    expect(send).toHaveBeenCalledTimes(2);
    expect(start).toHaveBeenCalledTimes(2);
    expect(
      Object.keys(localStorage).filter((k) => k.startsWith(DRIVE_UPLOAD_PREFIX) || k.startsWith(DRIVE_DOWNLOAD_PREFIX)),
    ).toEqual([]);
  });

  test("pauses all downloads, resumes preparation in a different view and cleans up a canceled ZIP", async () => {
    const user = userEvent.setup();
    const { start, release, driveDownloadPart } = setup();
    start.mockResolvedValue({ ...info, preparing: true, prepared: size });
    const prepare = vi
      .spyOn(downloadAPI, "prepareDownload")
      .mockImplementation(
        (_, signal) => new Promise((_resolve, reject) => signal.addEventListener("abort", () => reject(signal.reason))),
      );
    mockProject([projectFolder, documentFile]);
    renderDrive();
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const panel = await openTransfers(user);
    await waitFor(() => expect(prepare).toHaveBeenCalledTimes(1));
    await user.click(panel.getByText("Pause all"));
    expect(prepare.mock.calls[0][1].aborted).toBe(true);
    expect(panel.getAllByRole("button", { name: /Resume download/ })).toHaveLength(2);
    await user.click(screen.getByRole("link", { name: "Agents" }));
    const elsewhere = await openTransfers(user);
    await user.click(elsewhere.getByText("Resume all"));
    await waitFor(() => expect(prepare).toHaveBeenCalledTimes(2));
    await user.click(elsewhere.getByRole("button", { name: "Cancel transfer of Project" }));
    expect(release).toHaveBeenCalledTimes(1);
    expect(driveDownloadPart).toHaveBeenCalledWith(expect.objectContaining({ action: "discard" }));
    await waitFor(() => expect(prepare).toHaveBeenCalledTimes(3));
  });
  test("reconnects without duplicating writes and restarts only on explicit confirmation after a version change", async () => {
    const user = userEvent.setup();
    const { part, start, release } = setup();
    start
      .mockResolvedValueOnce(info)
      .mockRejectedValueOnce({ status: 409, code: "drive_download_changed" })
      .mockResolvedValue({ ...info, size: 3, version: "b".repeat(64) });
    part.mockRejectedValueOnce({ status: 0 }).mockResolvedValueOnce(new ArrayBuffer(3));
    mockProject([documentFile]);
    renderDrive();
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Download" }));
    const panel = await openTransfers(user);
    expect(await panel.findByText("Reconnecting")).toBeVisible();
    await act(async () => {
      window.dispatchEvent(new Event("online"));
    });
    expect(await panel.findByRole("alert")).toHaveTextContent("The cloud content changed");
    expect(part).toHaveBeenCalledTimes(1);
    await user.click(panel.getByText("Download again"));
    expect(await panel.findByText("Completed")).toBeVisible();
    expect(start.mock.calls[0][0].id).toBe(start.mock.calls[1][0].id);
    expect(start.mock.calls[2][0].id).not.toBe(start.mock.calls[0][0].id);
    expect(release).toHaveBeenCalledTimes(2);
  });
});

describe("resumable Drive uploads", () => {
  function waiting(signal: AbortSignal): Promise<never> {
    return new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }));
  }

  test("pauses after a confirmed chunk and resumes from the server offset without a status caption", async () => {
    mockProject([]);
    const user = userEvent.setup();
    const { uploadPartSize: size } = multipart;
    const progress = { offset: 0, done: false, path: "Target/video.bin" };
    const start = vi
      .spyOn(multipart, "startUpload")
      .mockResolvedValueOnce(progress)
      .mockResolvedValueOnce({ ...progress, offset: size });
    const part = vi
      .spyOn(multipart, "sendUploadPart")
      .mockResolvedValueOnce({ ...progress, offset: size })
      .mockImplementationOnce((_, _id, _n, _blob, signal) => waiting(signal))
      .mockResolvedValueOnce({ ...progress, offset: size + 8 });
    const finish = vi
      .spyOn(multipart, "completeUpload")
      .mockResolvedValue({ ...progress, offset: size + 8, done: true });
    const release = vi.spyOn(multipart, "releaseUpload").mockResolvedValue(undefined);
    const { container } = renderDrive();
    await screen.findByText("This directory is empty");
    await user.upload(
      container.querySelector<HTMLInputElement>("input[type=file]")!,
      new File([new Uint8Array(size + 8)], "video.bin"),
    );
    const panel = await openTransfers(user);
    expect(part).toHaveBeenCalledTimes(2);
    await user.click(panel.getByRole("button", { name: "Pause upload of video.bin" }));
    expect(part.mock.calls[1][4].aborted).toBe(true);
    expect(panel.queryByText("Paused")).toBeNull();
    expect(panel.getByRole("progressbar")).toHaveAttribute("aria-valuetext", "99% Paused");
    expect(panel.getByRole("button", { name: "Clear finished" })).toBeDisabled();
    expect(release).not.toHaveBeenCalled();
    await user.click(screen.getByRole("link", { name: "Agents" }));
    const outside = await openTransfers(user);
    await user.click(outside.getByRole("button", { name: "Resume upload of video.bin" }));
    expect(await outside.findByText("Completed")).toBeVisible();
    expect(start.mock.calls[1][1]).toBe(start.mock.calls[0][1]);
    expect(part.mock.calls.map((c) => [c[2], c[3].size])).toEqual([
      [1, size],
      [2, 8],
      [2, 8],
    ]);
    expect(finish).toHaveBeenCalledTimes(1);
    expect(release).toHaveBeenCalledWith(drive.drive_id, start.mock.calls[0][1]);
    expect(Object.keys(localStorage).some((k) => k.startsWith(DRIVE_UPLOAD_PREFIX))).toBe(false);
  });

  test("pausing a folder releases its slots, preserves completed entries and skips them on resume", async () => {
    mockProject([]);
    const user = userEvent.setup();
    const upload = vi
      .mocked(uploadDriveFile)
      .mockReset()
      .mockImplementation((_, path, _file, signal) => (path.endsWith("done") ? Promise.resolve() : waiting(signal)));
    const { container } = renderDrive();
    await screen.findByText("This directory is empty");
    const files = ["done", ...Array.from({ length: 11 }, (_, i) => String(i))].map((n) =>
      Object.defineProperty(new File(["a"], n), "webkitRelativePath", { value: "folder/" + n }),
    );
    fireEvent.change(container.querySelector("input[webkitdirectory]")!, { target: { files } });
    await user.upload(
      container.querySelector<HTMLInputElement>("input:not([webkitdirectory])[type=file]")!,
      new File(["b"], "other"),
    );
    const panel = await openTransfers(user);
    expect(upload).toHaveBeenCalledTimes(11);
    await user.click(panel.getByRole("button", { name: "Pause upload of folder" }));
    await waitFor(() => expect(upload.mock.calls.at(-1)?.[1]).toEqual("Target/other"));
    expect(panel.getByRole("progressbar", { name: "folder" })).toHaveAttribute("aria-valuenow", "8");
    await user.click(panel.getByRole("button", { name: "Pause all" }));
    expect(panel.getAllByRole("button", { name: /Resume upload/ })).toHaveLength(2);
    upload.mockResolvedValue(undefined);
    await user.click(panel.getByRole("button", { name: "Resume all" }));
    await waitFor(() => expect(panel.getAllByText("Completed")).toHaveLength(2));
    expect(upload.mock.calls.filter((c) => c[1].endsWith("/done"))).toHaveLength(1);
  });

  test("restores the correct account and requires the original web file after a reload", async () => {
    mockProject([]);
    const user = userEvent.setup();
    const upload = vi
      .mocked(uploadDriveFile)
      .mockReset()
      .mockImplementation((_, _path, _file, signal) => waiting(signal));
    const file = new File(["ab"], "source.txt", { lastModified: 1000 });
    const view = renderDrive();
    await screen.findByText("This directory is empty");
    await user.upload(view.container.querySelector<HTMLInputElement>("input[type=file]")!, file);
    const panel = await openTransfers(user);
    await user.click(panel.getByRole("button", { name: "Pause upload of source.txt" }));
    view.unmount();
    const other = render(workspace("/drive", "bob"), { wrapper: createQueryWrapper().wrapper });
    expect((await openTransfers(user)).queryByText("source.txt")).toBeNull();
    other.unmount();
    renderDrive();
    await screen.findByText("This directory is empty");
    const restored = await openTransfers(user);
    expect(restored.getByRole("button", { name: "Reselect original file" })).toBeVisible();
    const picker = restored.getByRole("listitem").querySelector("input")!;
    await user.upload(picker, new File(["xx"], "source.txt", { lastModified: 2000 }));
    expect(restored.getByRole("alert")).toHaveTextContent("Select the original");
    expect(upload).toHaveBeenCalledTimes(1);
    upload.mockResolvedValue(undefined);
    await user.upload(picker, file);
    expect(await restored.findByText("Completed")).toBeVisible();
    expect(upload.mock.calls[1][1]).toBe("Target/source.txt");
  });

  test.each([false, true])(
    "resumes a renamed copy from the original selection after reload (folder %s)",
    async (folder) => {
      const user = userEvent.setup();
      mockProject([]);
      const send = vi
        .mocked(uploadDriveFile)
        .mockReset()
        .mockImplementation((_, _path, _file, signal) => waiting(signal));
      const first = renderDrive();
      await screen.findByText("This directory is empty");
      const input = first.container.querySelector(
        folder ? "input[webkitdirectory]" : 'input[type="file"]:not([webkitdirectory])',
      )!;
      const file = new File(["data"], "draft.txt", { lastModified: 1000 });
      if (folder) Object.defineProperty(file, "webkitRelativePath", { value: "Project/sub/draft.txt" });
      const name = folder ? "Project (1)" : "draft (1).txt";
      const target = folder ? "Target/Project (1)/sub/draft.txt" : "Target/draft (1).txt";
      fireEvent.change(input, { target: { files: [file] } });
      fireEvent.change(input, { target: { files: [file] } });
      await user.click(await screen.findByRole("button", { name: "Upload a copy" }));
      const panel = await openTransfers(user);
      await user.click(panel.getByRole("button", { name: "Pause upload of " + name }));
      expect(send.mock.calls[1][1]).toBe(target);
      first.unmount();

      renderDrive();
      await screen.findByText("This directory is empty");
      const restored = await openTransfers(user);
      const copy = restored.getByText(name).closest("li")!;
      send.mockResolvedValue(undefined);
      fireEvent.change(copy.querySelector("input")!, { target: { files: [file] } });
      await waitFor(() => expect(send).toHaveBeenCalledTimes(3));
      expect(send.mock.calls[2][1]).toBe(target);
      expect(await within(copy).findByText("Completed")).toBeVisible();
      expect(restored.getAllByText(folder ? "Reselect original folder" : "Reselect original file")).toHaveLength(1);
    },
  );

  test("retries when the network returns and cancel releases the unfinished multipart upload", async () => {
    mockProject([]);
    const user = userEvent.setup();
    const progress = { path: "Target/recording.bin", offset: 0, done: false };
    const start = vi
      .spyOn(multipart, "startUpload")
      .mockRejectedValueOnce(new TypeError("offline"))
      .mockResolvedValue(progress);
    const part = vi
      .spyOn(multipart, "sendUploadPart")
      .mockImplementation((_, _id, _n, _blob, signal) => waiting(signal));
    const release = vi
      .spyOn(multipart, "releaseUpload")
      .mockRejectedValueOnce(new TypeError("offline"))
      .mockResolvedValue(undefined);
    const { container } = renderDrive();
    await screen.findByText("This directory is empty");
    await user.upload(
      container.querySelector<HTMLInputElement>("input[type=file]")!,
      new File([new Uint8Array(multipart.uploadPartSize)], "recording.bin"),
    );
    const panel = await openTransfers(user);
    expect(await panel.findByText("Reconnecting")).toBeVisible();
    await act(async () => {
      window.dispatchEvent(new Event("online"));
    });
    expect(start.mock.calls[1][1]).toBe(start.mock.calls[0][1]);
    await user.click(panel.getByRole("button", { name: "Pause upload of recording.bin" }));
    await user.click(panel.getByRole("button", { name: "Cancel transfer of recording.bin" }));
    expect(part).toHaveBeenCalledTimes(1);
    expect(release).toHaveBeenCalledWith(drive.drive_id, start.mock.calls[0][1]);
    expect(Object.keys(localStorage).some((key) => key.includes(".cleanup."))).toBe(true);
    await act(async () => {
      window.dispatchEvent(new Event("online"));
    });
    expect(release).toHaveBeenCalledTimes(2);
    expect(Object.keys(localStorage).some((key) => key.includes(".cleanup."))).toBe(false);
    expect(panel.getByText("Canceled")).toBeVisible();
    expect(panel.queryByRole("button", { name: /Resume/ })).toBeNull();
  });

  test.each([true, false])("restores desktop sources and respects explicit pause (%s)", async (paused) => {
    mockProject([]);
    const user = userEvent.setup();
    const readDriveUpload = vi.fn().mockResolvedValue(new Uint8Array([0, 1]).buffer);
    const forgetDriveUpload = vi.fn().mockResolvedValue(undefined);
    vi.mocked(vi.spyOn(platform, "getDesktopBridge"), { partial: true }).mockReturnValue({
      rememberDriveUpload: vi.fn().mockResolvedValue("receipt"),
      readDriveUpload,
      forgetDriveUpload,
    });
    const send = vi
      .mocked(uploadDriveFile)
      .mockReset()
      .mockImplementationOnce((_, _path, _file, signal) => waiting(signal))
      .mockResolvedValue(undefined);
    const view = renderDrive();
    await screen.findByText("This directory is empty");
    await user.upload(
      view.container.querySelector<HTMLInputElement>("input[type=file]")!,
      new File(["ab"], "original.bin"),
    );
    const panel = await openTransfers(user);
    if (paused) await user.click(panel.getByRole("button", { name: "Pause upload of original.bin" }));
    view.unmount();
    renderDrive();
    await screen.findByText("This directory is empty");
    const next = await openTransfers(user);
    if (paused) {
      expect(readDriveUpload).not.toHaveBeenCalled();
      await user.click(next.getByRole("button", { name: "Resume upload of original.bin" }));
    }
    expect(await next.findByText("Completed")).toBeVisible();
    expect(readDriveUpload).toHaveBeenCalledWith("receipt", 0);
    expect(send).toHaveBeenCalledTimes(2);
    expect(forgetDriveUpload).toHaveBeenCalledWith("receipt");
  });
});
