// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchAgentToolControls, updateAgentToolControls, type AgentToolControls } from "@/api/agents";
import { desktopPermissions } from "@/api/computerUse";
import { createTranslator } from "@/shared/i18n";
import { AgentToolsPanel } from "./AgentToolsPanel";

vi.mock("@/api/computerUse", () => ({ desktopPermissions: vi.fn() }));
vi.mock("@/api/agents", () => ({
  fetchAgentToolControls: vi.fn(),
  updateAgentToolControls: vi.fn(),
}));

const t = createTranslator("en");

afterEach(() => vi.resetAllMocks());

describe("AgentToolsPanel", () => {
  it.each([false, undefined])("hides saved app management with capability %s", async (capability) => {
    vi.mocked(fetchAgentToolControls).mockResolvedValue({
      resource_version: "v",
      restart_required: false,
      can_manage_desktop_permissions: capability,
      tools: [{ id: "computer_use", group: "platform", enabled: true }],
    });
    render(<AgentToolsPanel agentID="a" t={t} />);
    expect(await screen.findByRole("switch", { name: "Computer use" })).toBeChecked();
    expect(screen.queryByRole("button", { name: "Manage approved apps" })).not.toBeInTheDocument();
    expect(desktopPermissions).not.toHaveBeenCalled();
  });

  it("revokes one saved app without enabling a disabled computer tool", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchAgentToolControls).mockResolvedValue({
      resource_version: "v",
      restart_required: false,
      can_manage_desktop_permissions: true,
      tools: [{ id: "computer_use", group: "platform", enabled: false }],
    });
    const permission = { room: "r", title: "Work", app: "Notes" };
    vi.mocked(desktopPermissions).mockResolvedValueOnce([permission]).mockResolvedValueOnce([]);
    render(<AgentToolsPanel agentID="a" t={t} />);
    await user.click(await screen.findByRole("button", { name: "Manage approved apps" }));
    await user.click(await screen.findByRole("button", { name: "Revoke Notes in Work" }));
    expect(desktopPermissions).toHaveBeenLastCalledWith("a", permission);
    expect(await screen.findByText(/Ask each time/)).toBeVisible();
    expect(updateAgentToolControls).not.toHaveBeenCalled();
  });
  it("lists Browser use separately and includes Shell in standard tools", async () => {
    const user = userEvent.setup();
    const catalog: AgentToolControls = {
      resource_version: "v1",
      restart_required: false,
      fixed_tools: ["request_user_input"],
      tools: [
        {
          id: "shell_tool",
          group: "builtin",
          tools: ["exec_command", "write_stdin"],
          enabled: false,
        },
        { id: "view_image", group: "builtin", enabled: false },
        { id: "drive_delete", group: "platform", enabled: false },
        { id: "browser_use", group: "browser", enabled: true },
      ],
    };
    vi.mocked(fetchAgentToolControls).mockResolvedValue(catalog);
    vi.mocked(updateAgentToolControls).mockResolvedValue(catalog);
    render(<AgentToolsPanel agentID="agent" agentName="Alice" t={t} />);
    const shell = await screen.findByRole("switch", { name: "Run shell commands" });
    expect(shell).toHaveAccessibleDescription(/sending input/);
    expect(screen.getByText("request_user_input")).toBeInTheDocument();
    const switches = screen.getAllByRole("switch");
    expect(switches).toHaveLength(4);
    const browser = screen.getByRole("switch", { name: "Browser use" });
    expect(browser).toBeChecked();
    expect(browser.closest("details")?.querySelector("summary")).toHaveTextContent("Browser");
    expect(shell.closest("li")).not.toHaveTextContent("High risk");
    for (const control of switches) expect(control).toHaveAttribute("data-size", "sm");
    const builtin = screen.getByText("Runtime built-ins");
    await user.click(builtin);
    expect(builtin.closest("details")).not.toHaveAttribute("open");
    await user.click(builtin);
    expect(builtin.closest("details")).toHaveAttribute("open");
    const deleteDrive = screen.getByRole("switch", { name: "Delete Drive files and directories" });
    await user.click(deleteDrive);
    expect(screen.getByRole("alert")).toHaveTextContent("Alice");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(updateAgentToolControls).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Enable standard tools" }));
    expect(updateAgentToolControls).toHaveBeenCalledWith(
      "agent",
      "v1",
      { shell_tool: true, view_image: true, browser_use: true },
      undefined,
    );
    await user.click(browser);
    expect(updateAgentToolControls).toHaveBeenLastCalledWith("agent", "v1", { browser_use: false }, undefined);
  });

  it("reuses the count status while a switch update is pending", async () => {
    const catalog: AgentToolControls = {
      resource_version: "v1",
      restart_required: false,
      tools: [{ id: "view_image", group: "builtin", enabled: true }],
    };
    let finish!: (result: AgentToolControls) => void;
    vi.mocked(fetchAgentToolControls).mockResolvedValue(catalog);
    vi.mocked(updateAgentToolControls).mockReturnValueOnce(new Promise((resolve) => (finish = resolve)));
    render(<AgentToolsPanel agentID="agent" t={t} />);
    const control = await screen.findByRole("switch");
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("1 of 1 controls enabled");
    await userEvent.click(control);
    expect(screen.getByRole("status")).toBe(status);
    expect(status).toHaveTextContent(t("agentToolsSaving"));
    expect(control).toBeDisabled();
    finish({ ...catalog, resource_version: "v2", tools: [{ ...catalog.tools[0], enabled: false }] });
    await waitFor(() => expect(control).toBeEnabled());
    expect(screen.getByRole("status")).toBe(status);
    expect(status).toHaveTextContent("0 of 1 controls enabled");
    expect(control).not.toBeChecked();
  });

  it("updates only pending switches and serializes rapid edits against fresh versions", async () => {
    const catalog: AgentToolControls = {
      resource_version: "v1",
      restart_required: false,
      tools: [
        { id: "view_image", group: "builtin", enabled: true },
        { id: "csgclaw_upload_file", group: "platform", enabled: false },
        { id: "shell_tool", group: "builtin", enabled: false },
      ],
    };
    const updated = {
      ...catalog,
      resource_version: "v2",
      tools: catalog.tools.map((tool) => ({ ...tool, enabled: false })),
    };
    let finish!: (result: AgentToolControls) => void;
    vi.mocked(fetchAgentToolControls).mockResolvedValue(catalog);
    vi.mocked(updateAgentToolControls)
      .mockReturnValueOnce(new Promise((resolve) => (finish = resolve)))
      .mockResolvedValueOnce({
        ...updated,
        resource_version: "v3",
        tools: updated.tools.map((tool) => ({ ...tool, enabled: tool.id === "csgclaw_upload_file" })),
      });
    render(<AgentToolsPanel agentID="agent" t={t} />);
    const image = await screen.findByRole("switch", { name: "View images" });
    const shell = screen.getByRole("switch", { name: "Run shell commands" });
    const upload = screen.getByRole("switch", { name: "Upload files" });
    await userEvent.click(image);
    expect(image).not.toBeChecked();
    expect(image).toBeDisabled();
    expect(upload).toBeEnabled();
    await userEvent.click(upload);
    expect(upload).toBeChecked();
    expect(upload).toBeDisabled();
    expect(shell).toBeEnabled();
    expect(updateAgentToolControls).toHaveBeenCalledTimes(1);
    finish(updated);
    await waitFor(() => expect(upload).toBeEnabled());
    expect(updateAgentToolControls).toHaveBeenLastCalledWith("agent", "v2", { csgclaw_upload_file: true }, undefined);
    expect(image).not.toBeChecked();
    expect(upload).toBeChecked();
  });

  it("rolls back a rejected change using the refreshed server state", async () => {
    const catalog: AgentToolControls = {
      resource_version: "v1",
      restart_required: false,
      tools: [{ id: "view_image", group: "builtin", enabled: true }],
    };
    vi.mocked(fetchAgentToolControls).mockResolvedValue(catalog);
    vi.mocked(updateAgentToolControls).mockRejectedValueOnce(new Error("conflict"));
    render(<AgentToolsPanel agentID="agent" t={t} />);
    const image = await screen.findByRole("switch");
    await userEvent.click(image);
    expect(await screen.findByRole("alert")).toBeVisible();
    expect(image).toBeChecked();
    expect(image).toBeEnabled();
  });

  it("can allow Drive uploads while keeping deletion disabled", async () => {
    const catalog: AgentToolControls = {
      drive_id: "personal-alice",
      resource_version: "v1",
      restart_required: false,
      tools: [
        { id: "drive_upload", group: "platform", enabled: false },
        { id: "drive_delete", group: "platform", enabled: false },
      ],
    };
    vi.mocked(fetchAgentToolControls).mockResolvedValue(catalog);
    vi.mocked(updateAgentToolControls).mockResolvedValue({
      ...catalog,
      resource_version: "v2",
      tools: catalog.tools.map((tool) => ({ ...tool, enabled: tool.id === "drive_upload" })),
    });
    render(<AgentToolsPanel agentID="agent" t={t} />);
    await userEvent.click(await screen.findByRole("switch", { name: "Upload to personal Drive" }));
    expect(updateAgentToolControls).toHaveBeenCalledWith("agent", "v1", { drive_upload: true }, "personal-alice");
    expect(screen.getByRole("switch", { name: "Delete Drive files and directories" })).not.toBeChecked();
  });

  it("uses the runtime list and saves all visible controls in one write", async () => {
    const catalog: AgentToolControls = {
      resource_version: "v1",
      restart_required: false,
      tools: [
        { id: "shell_tool", group: "builtin", enabled: true, tools: ["exec_command", "write_stdin"] },
        { id: "future_platform_tool", group: "platform", enabled: true },
      ],
    };
    vi.mocked(fetchAgentToolControls).mockResolvedValue(catalog);
    vi.mocked(updateAgentToolControls).mockResolvedValue({
      ...catalog,
      resource_version: "v2",
      tools: catalog.tools.map((tool) => ({ ...tool, enabled: false })),
    });

    render(<AgentToolsPanel agentID="agent" t={t} />);
    expect(await screen.findByRole("switch", { name: "Run shell commands" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "future_platform_tool" })).toBeChecked();
    expect(screen.getAllByRole("switch")).toHaveLength(2);
    await userEvent.click(screen.getByRole("button", { name: "Disable configurable tools" }));
    expect(updateAgentToolControls).toHaveBeenCalledWith(
      "agent",
      "v1",
      {
        shell_tool: false,
        future_platform_tool: false,
      },
      undefined,
    );
    await waitFor(() => expect(screen.getByRole("switch", { name: "Run shell commands" })).not.toBeChecked());
    expect(screen.getByRole("button", { name: "Disable configurable tools" })).toBeDisabled();
  });

  it("retries applying saved states using the refreshed resource version", async () => {
    const original: AgentToolControls = {
      tools: [{ id: "shell_tool", group: "builtin", enabled: true }],
      resource_version: "v1",
      restart_required: false,
    };
    const pending: AgentToolControls = {
      tools: [{ id: "shell_tool", group: "builtin", enabled: false }],
      resource_version: "v2",
      restart_required: true,
      restart_retry_available: true,
    };
    vi.mocked(fetchAgentToolControls).mockResolvedValueOnce(original).mockResolvedValueOnce(pending);
    vi.mocked(updateAgentToolControls)
      .mockRejectedValueOnce({ code: "runtime_config_apply_failed" })
      .mockResolvedValueOnce({
        ...pending,
        resource_version: "v3",
        restart_required: false,
        restart_retry_available: false,
      });

    render(<AgentToolsPanel agentID="agent" t={t} />);
    await userEvent.click(await screen.findByRole("switch", { name: "Run shell commands" }));
    const retry = await screen.findByRole("button", { name: "Retry applying settings" });
    expect(screen.getByRole("switch", { name: "Run shell commands" })).not.toBeChecked();
    await userEvent.click(retry);
    expect(updateAgentToolControls).toHaveBeenLastCalledWith("agent", "v2", { shell_tool: false }, undefined);
    await waitFor(() => expect(retry).not.toBeInTheDocument());
  });

  it("refreshes after runtime changes and when the window regains focus", async () => {
    const before: AgentToolControls = {
      tools: [{ id: "dsh_present", group: "platform", enabled: true }],
      resource_version: "v1",
      restart_required: true,
      restart_retry_available: true,
    };
    vi.mocked(fetchAgentToolControls)
      .mockResolvedValueOnce(before)
      .mockResolvedValueOnce({
        tools: [{ id: "dsh_todo", group: "builtin", enabled: true }],
        resource_version: "v2",
        restart_required: false,
      })
      .mockResolvedValueOnce({
        tools: [{ id: "dsh_todo", group: "builtin", enabled: false }],
        resource_version: "v3",
        restart_required: false,
      });

    const { rerender } = render(<AgentToolsPanel agentID="agent" agentRevision="before" t={t} />);
    expect(await screen.findByRole("button", { name: "Retry applying settings" })).toBeVisible();
    rerender(<AgentToolsPanel agentID="agent" agentRevision="after" t={t} />);
    const plan = await screen.findByRole("switch", { name: "Manage task plans" });
    expect(plan).toBeChecked();
    expect(screen.queryByRole("button", { name: "Retry applying settings" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("switch")).toHaveLength(1);

    fireEvent(window, new Event("focus"));
    await waitFor(() => expect(plan).not.toBeChecked());
  });

  it("clears a previous save error when another client finishes applying those settings", async () => {
    const before: AgentToolControls = {
      tools: [{ id: "shell_tool", group: "builtin", enabled: true }],
      resource_version: "v1",
      restart_required: false,
    };
    const pending: AgentToolControls = {
      tools: [{ id: "shell_tool", group: "builtin", enabled: false }],
      resource_version: "v2",
      restart_required: true,
      restart_retry_available: true,
    };
    vi.mocked(fetchAgentToolControls)
      .mockResolvedValueOnce(before)
      .mockResolvedValueOnce(pending)
      .mockResolvedValueOnce({ ...before, resource_version: "v3" })
      .mockResolvedValueOnce({
        ...pending,
        resource_version: "v4",
        restart_required: false,
        restart_retry_available: false,
      });
    vi.mocked(updateAgentToolControls).mockRejectedValueOnce({ code: "runtime_config_apply_failed" });

    const { rerender } = render(<AgentToolsPanel agentID="agent" agentRevision="before" t={t} />);
    await userEvent.click(await screen.findByRole("switch", { name: "Run shell commands" }));
    expect(await screen.findByRole("button", { name: "Retry applying settings" })).toBeVisible();
    expect(screen.getByRole("alert")).toBeVisible();

    rerender(<AgentToolsPanel agentID="agent" agentRevision="unrelated" t={t} />);
    await waitFor(() => expect(screen.getByRole("switch", { name: "Run shell commands" })).toBeChecked());
    expect(screen.getByRole("alert")).toBeVisible();

    rerender(<AgentToolsPanel agentID="agent" agentRevision="applied" t={t} />);
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(screen.getByRole("switch", { name: "Run shell commands" })).not.toBeChecked();
    expect(screen.queryByRole("button", { name: "Retry applying settings" })).not.toBeInTheDocument();
  });

  it("hides the section for an empty capability list", async () => {
    vi.mocked(fetchAgentToolControls).mockResolvedValue({ tools: [], resource_version: "v1", restart_required: false });
    render(<AgentToolsPanel agentID="agent" t={t} />);
    await waitFor(() => expect(screen.queryByRole("region", { name: "Tools" })).not.toBeInTheDocument());
  });
});
