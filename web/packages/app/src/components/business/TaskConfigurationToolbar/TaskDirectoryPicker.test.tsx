import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { listServerDirectories } from "@/api/agents";
import type { usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import { createTranslator } from "@/shared/i18n";
import { cloudTaskDirectory, rememberCloudTaskDirectory } from "@/shared/storage/taskDirectories";
import { TaskDirectoryPicker } from "./TaskDirectoryPicker";

vi.mock("@/api/agents", () => ({ listServerDirectories: vi.fn() }));

const translate = createTranslator("zh");
const t = (key: string) => (key.startsWith("errors.") ? translate(key) : key);

function renderPicker(onChoose = vi.fn().mockResolvedValue(undefined)) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <TaskDirectoryPicker
          value=""
          defaultDirectory="/workspace/default"
          locked={false}
          disabled={false}
          onChoose={onChoose}
          t={t}
        />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

beforeEach(() => vi.clearAllMocks());
afterEach(() => vi.restoreAllMocks());

it("keeps an unavailable manual path unapplied and clears the stale error while correcting it", async () => {
  vi.mocked(listServerDirectories).mockRejectedValue({
    status: 400,
    code: "server_directory_unavailable",
    message: "Cannot list the requested server directory",
  });
  const onChoose = vi.fn().mockResolvedValue(undefined);
  const user = userEvent.setup();
  renderPicker(onChoose);

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("button", { name: "iaWorkdirManual" }));
  const path = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.type(path, "/missing/path");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("工作目录不存在或不可用，请选择一个可访问的目录。");
  expect(onChoose).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog")).toBeVisible();

  await user.clear(path);
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  await user.type(path, "/workspace/project");
  vi.mocked(listServerDirectories).mockResolvedValue({
    path: "/workspace/project",
    parent: "/workspace",
    directories: [],
  });
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(await screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(listServerDirectories).toHaveBeenLastCalledWith("/workspace/project");
  expect(onChoose).toHaveBeenCalledExactlyOnceWith("/workspace/project");
});

it("localizes an apply failure returned after the directory probe succeeds", async () => {
  vi.mocked(listServerDirectories).mockResolvedValue({
    path: "/workspace/project",
    parent: "/workspace",
    directories: [],
  });
  const onChoose = vi.fn().mockRejectedValue({
    status: 400,
    code: "working_directory_unavailable",
    message: "working directory is unavailable",
  });
  const user = userEvent.setup();
  renderPicker(onChoose);

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("button", { name: "iaWorkdirManual" }));
  const path = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.clear(path);
  await user.type(path, "/workspace/project");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("工作目录不存在或不可用，请选择一个可访问的目录。");
  expect(screen.getByRole("dialog")).toBeVisible();
  expect(onChoose).toHaveBeenCalledExactlyOnceWith("/workspace/project");
});

it("reports a verification failure instead of a server-directory error when the manual probe fails", async () => {
  vi.mocked(listServerDirectories).mockRejectedValue(new Error("Failed to fetch"));
  const onChoose = vi.fn().mockResolvedValue(undefined);
  const user = userEvent.setup();
  renderPicker(onChoose);

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("button", { name: "iaWorkdirManual" }));
  const path = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.type(path, "/workspace/project");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("无法校验工作目录，请检查路径或稍后重试。");
  expect(screen.getByRole("dialog")).toBeVisible();
  expect(onChoose).not.toHaveBeenCalled();
});

it("preserves known API error codes when localizing a manual probe failure", async () => {
  vi.mocked(listServerDirectories).mockRejectedValue({
    status: 401,
    code: "server_directory_unauthorized",
    message: "server directory browsing unauthorized",
  });
  const onChoose = vi.fn().mockResolvedValue(undefined);
  const user = userEvent.setup();
  renderPicker(onChoose);

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("button", { name: "iaWorkdirManual" }));
  const path = screen.getByRole("textbox", { name: "taskConfigurationDirectoryPath" });
  await user.type(path, "/workspace/project");
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("没有浏览服务端目录的权限，请检查 CSGClaw 服务认证。");
  expect(screen.getByRole("dialog")).toBeVisible();
  expect(onChoose).not.toHaveBeenCalled();
});

it("applies the default directory selection without probing the server", async () => {
  const onChoose = vi.fn().mockResolvedValue(undefined);
  const user = userEvent.setup();
  renderPicker(onChoose);

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: /iaWorkdirDefault/ }));

  expect(listServerDirectories).not.toHaveBeenCalled();
  expect(onChoose).toHaveBeenCalledExactlyOnceWith("");
});

it("applies a cloud directory through the drive API without treating it as a local path", async () => {
  vi.spyOn(await import("@/api/driveWorkspace"), "getMissingDriveDirectories").mockResolvedValue([]);
  const onSelect = vi.fn().mockResolvedValue(undefined);
  const drive = { drive_id: "drive-1", user_id: "user", mount_point: "/cloud", can_open_locally: false };
  const recent = cloudTaskDirectory(drive, "projects");
  rememberCloudTaskDirectory(recent);
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <TaskDirectoryPicker
          value="/cloud/projects"
          defaultDirectory="/workspace/default"
          cloudDrive={{
            id: "drive-1",
            personal: { data: drive, isPending: false } as ReturnType<typeof usePersonalDrive>,
            account: { authenticated: true } as never,
            onSelect,
          }}
          locked={false}
          disabled={false}
          onChoose={vi.fn()}
          t={(key) => key}
        />
      </MemoryRouter>
    </QueryClientProvider>,
  );

  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(await screen.findByRole("option", { name: /projects/ }));

  await waitFor(() => expect(onSelect).toHaveBeenCalledWith(recent));
  expect(recent.directory).toBe("/cloud/projects");
  expect(listServerDirectories).not.toHaveBeenCalled();
});
