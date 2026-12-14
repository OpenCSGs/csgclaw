import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, expect, it, vi } from "vitest";
import { beginScionLogin, fetchScionRepositories, type AppInstallation } from "@/api/apps";
import { TaskDirectoryPicker } from "./TaskDirectoryPicker";
import { useAgentApps } from "@/components/business/Apps";
import { prepareOAuthNavigation } from "@/shared/platform/externalNavigation";

vi.mock("@/components/business/Apps", () => ({ useAgentApps: vi.fn() }));
vi.mock("@/api/apps", () => ({ fetchScionRepositories: vi.fn(), beginScionLogin: vi.fn() }));
vi.mock("@/shared/platform/externalNavigation", () => ({
  prepareOAuthNavigation: vi.fn(() => ({ open: async () => true, close: vi.fn() })),
}));

const url = "https://scion.opencsg.com/team/project/repo";
const account = {
  app_id: "scion",
  kind: "cli",
  status: "connected",
  installation_id: "account",
  authorized: true,
  enabled: true,
  scion_account_authorized_at: "2026-12-11T00:00:00Z",
} as AppInstallation;

function fixture(onSelect = vi.fn().mockResolvedValue(undefined), client = new QueryClient()) {
  return (
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <TaskDirectoryPicker
          value=""
          defaultDirectory=""
          scion={{ agentID: "agent", onSelect }}
          locked={false}
          disabled={false}
          onChoose={vi.fn()}
          t={(key) => key}
        />
      </MemoryRouter>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
});

it("preloads the agent's first page before opening the dialog and keeps the search on refresh", async () => {
  vi.mocked(useAgentApps).mockReturnValue({
    items: [account],
    resources: [account],
  } as ReturnType<typeof useAgentApps>);
  vi.mocked(fetchScionRepositories)
    .mockResolvedValueOnce({ items: [] })
    .mockResolvedValueOnce({ items: [{ name: "team/project/repo", url }] });
  const user = userEvent.setup();
  render(fixture());
  expect(fetchScionRepositories).not.toHaveBeenCalled();
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  expect(fetchScionRepositories).toHaveBeenCalledExactlyOnceWith("agent", "account", "", expect.any(AbortSignal));
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
  expect(screen.getByText("taskScionEmpty")).toBeVisible();
  expect(fetchScionRepositories).toHaveBeenCalledTimes(1);
  const search = screen.getByRole("textbox", { name: "taskScionSearch" });
  await user.type(search, "project");
  await user.click(screen.getByRole("button", { name: "scionRefresh" }));
  expect(await screen.findByRole("button", { name: "team/project/repo" })).toBeVisible();
  expect(search).toHaveValue("project");
  await user.click(screen.getByRole("button", { name: "cancel" }));
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
  expect(screen.getByRole("button", { name: "team/project/repo" })).toBeVisible();
  expect(fetchScionRepositories).toHaveBeenCalledTimes(2);
});

it("lists and searches repositories for an enabled account, then applies only the selection", async () => {
  const onSelect = vi.fn().mockResolvedValue(undefined);
  vi.mocked(useAgentApps).mockReturnValue({
    items: [account],
    resources: [account],
  } as ReturnType<typeof useAgentApps>);
  vi.mocked(fetchScionRepositories)
    .mockResolvedValueOnce({
      items: [{ name: "owner/other", url: "https://scion.opencsg.com/owner/other" }],
      next_page_token: "next",
    })
    .mockResolvedValueOnce({ items: [{ name: "team/project/repo", url }] });
  const user = userEvent.setup();
  render(fixture(onSelect));
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
  await screen.findByRole("button", { name: "owner/other" });
  await user.type(screen.getByRole("textbox", { name: "taskScionSearch" }), "project");
  expect(screen.getByText("taskScionNoMatchLoaded")).toBeVisible();
  expect(screen.queryByText("taskScionNoMatch")).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "taskScionLoadMore" }));
  await screen.findByRole("button", { name: "team/project/repo" });
  expect(screen.queryByRole("button", { name: "owner/other" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "team/project/repo" }));
  await user.click(screen.getByRole("button", { name: "taskConfigurationApply" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(fetchScionRepositories).toHaveBeenLastCalledWith("agent", "account", "next", expect.any(AbortSignal));
  expect(onSelect).toHaveBeenCalledWith(url);
});

it("requires confirmation before replacing a repository-scoped authorization", async () => {
  const bind = vi.fn().mockResolvedValue(undefined);
  const state = { items: [{ ...account, scion_repository: "owner/legacy" }], resources: [account], bind };
  vi.mocked(useAgentApps).mockReturnValue(state as unknown as ReturnType<typeof useAgentApps>);
  const user = userEvent.setup();
  render(fixture());
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
  expect(screen.getByRole("heading", { name: "taskScionEnableTitle" })).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "taskScionEnable" }));
  expect(bind).not.toHaveBeenCalled();
  expect(screen.getByText("taskScionConfirmScopeHint")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "taskScionConfirmScope" }));
  expect(bind).toHaveBeenCalledExactlyOnceWith("account");
  expect(fetchScionRepositories).not.toHaveBeenCalled();
});

it("offers reconnection when Scion rejects the stored account", async () => {
  const bind = vi.fn().mockRejectedValue({ status: 401, code: "scion_account_required" });
  vi.mocked(useAgentApps).mockReturnValue({
    items: [],
    resources: [account],
    bind,
  } as unknown as ReturnType<typeof useAgentApps>);
  const user = userEvent.setup();
  render(fixture());
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
  await user.click(screen.getByRole("button", { name: "taskScionEnable" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("errors.scion_account_required");
  expect(screen.getByRole("button", { name: "taskScionReconnect" })).toBeEnabled();
  expect(screen.queryByText("taskScionAccountConnected")).not.toBeInTheDocument();
  vi.mocked(beginScionLogin).mockResolvedValue({ login_url: "https://scion.opencsg.com/" });
  await user.click(screen.getByRole("button", { name: "taskScionReconnect" }));
  expect(prepareOAuthNavigation).toHaveBeenCalledWith("opencsg-auth", { newTab: true });
  expect(beginScionLogin).toHaveBeenCalledWith("account", window.location.href, { completeInNewTab: true });
});

it("waits for the saved OAuth authorization before refreshing repositories", async () => {
  const controller = { items: [account], resources: [account] } as ReturnType<typeof useAgentApps>;
  vi.mocked(useAgentApps).mockReturnValue(controller);
  vi.mocked(fetchScionRepositories)
    .mockResolvedValueOnce({ items: [{ name: "team/project/repo", url }] })
    .mockRejectedValueOnce({ status: 401, code: "scion_account_required" })
    .mockResolvedValueOnce({ items: [{ name: "team/project/repo", url }] });
  vi.mocked(beginScionLogin).mockResolvedValue({ login_url: "https://scion.opencsg.com/" });
  const user = userEvent.setup();
  const client = new QueryClient();
  const onSelect = vi.fn().mockResolvedValue(undefined);
  const { rerender } = render(fixture(onSelect, client));
  await user.click(screen.getByRole("combobox", { name: "iaWorkdirTitle" }));
  await user.click(screen.getByRole("option", { name: "iaWorkdirCsgScionEntry" }));
  await user.click(await screen.findByRole("button", { name: "team/project/repo" }));
  await user.type(screen.getByRole("textbox", { name: "taskScionSearch" }), "project");
  await act(() => client.invalidateQueries({ queryKey: ["scion-repositories"] }));
  await user.click(await screen.findByRole("button", { name: "taskScionReconnect" }));
  expect(await screen.findByText("taskScionAwaitingAuthorization")).toBeInTheDocument();
  expect(fetchScionRepositories).toHaveBeenCalledTimes(2);

  vi.mocked(useAgentApps).mockReturnValue({
    ...controller,
    resources: [{ ...account, scion_account_authorized_at: "2026-12-11T00:01:00Z" }],
  });
  rerender(fixture(onSelect, client));
  expect(await screen.findByRole("button", { name: "team/project/repo", pressed: true })).toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "taskScionSearch" })).toHaveValue("project");
  expect(fetchScionRepositories).toHaveBeenCalledTimes(3);
});
