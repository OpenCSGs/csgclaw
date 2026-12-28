import { fetchAuthStatus, beginAuthLogin, logoutAuth } from "@/api/auth";
import { useAuthController } from "@/hooks/workspace/useAuthController";
import { saveRelayLogin, takeRelayLogin } from "@/shared/storage/relayLogin";
import { RELAY_LOGIN_DRAFT_KEY } from "@/shared/storage/keys";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { updateRelaySettings, fetchRelayPublication, publishRelayAgent, unpublishRelayAgent } from "@/api/relay";
import { useRelayPublication } from "@/hooks/workspace/useRelayPublication";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { TranslateFn } from "@/models/conversations";
import { AgenticHubChannel } from "./AgenticHubChannel";

vi.mock("@/api/scionRegistry", () => ({ scionPublication: vi.fn(), changeScionPublication: vi.fn() }));
vi.mock("@/api/scionRooms", () => ({ scionRepositories: vi.fn() }));
vi.mock("@/api/relay", () => ({
  updateRelaySettings: vi.fn(),
  fetchRelayPublication: vi.fn(),
  publishRelayAgent: vi.fn(),
  unpublishRelayAgent: vi.fn(),
}));

const settings = { execution_mode: "read_only", keep_awake: true } as const;
const initial = {
  configured: true,
  endpoint: "https://example.test/api/v1/relay",
  site: "https://example.test",
  published: false,
  keep_awake_supported: true,
};

const login = vi.fn();
function Harness() {
  return (
    <AgenticHubChannel
      onLogin={login}
      controller={useRelayPublication("agent-alpha")}
      agentName="Alpha"
      readOnlySupported
      t={((key: string) => key) as TranslateFn}
    />
  );
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(fetchRelayPublication).mockResolvedValue(initial);
  vi.mocked(publishRelayAgent).mockResolvedValue({
    ...initial,
    published: true,
    personal: settings,
    keep_awake_active: true,
    agent: { id: "agt_alpha", status: "online", busy: false },
  });
  vi.mocked(unpublishRelayAgent).mockResolvedValue(initial);
});

it("uses the signed-in account, disables organizations and submits the real connection options", async () => {
  const user = userEvent.setup();
  const queryClient = new QueryClient();
  queryClient.setQueryData(workspaceQueryKeys.authStatus(), { authenticated: true, user_id: "alice" });
  render(
    <QueryClientProvider client={queryClient}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  expect(screen.getByText("example.test")).toBeInTheDocument();
  expect(screen.getByText("@alice")).toBeInTheDocument();
  expect(screen.getByText("agenticHubOnlyMyAccount")).toBeVisible();
  expect(screen.getAllByRole("radio")).toHaveLength(2);
  expect(screen.getByRole("switch")).toBeChecked();
  await user.click(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" }));
  await user.click(screen.getByRole("button", { name: "agenticHubConnectAction" }));
  expect(publishRelayAgent).toHaveBeenCalledWith("agent-alpha", settings);
  vi.mocked(fetchRelayPublication).mockResolvedValue(await vi.mocked(publishRelayAgent).mock.results[0].value);

  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  expect(screen.getAllByText("relayConnectedOnline").length).toBeGreaterThan(0);
  expect(screen.getByText("agenticHubPersonalUsage")).toBeInTheDocument();
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "agenticHubDisconnect" }));
  await user.click(screen.getByRole("button", { name: "agenticHubDisconnect" }));
  expect(unpublishRelayAgent).toHaveBeenCalledWith("agent-alpha");
});

it("keeps the selected options after sign-in and waits for explicit confirmation", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  client.setQueryData(workspaceQueryKeys.authStatus(), { authenticated: false });
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  await user.click(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" }));
  await user.click(screen.getByRole("button", { name: "relayLoginAction" }));
  expect(login).toHaveBeenCalledOnce();
  client.setQueryData(workspaceQueryKeys.authStatus(), { authenticated: true, user_id: "bob" });
  expect(await screen.findByText(/@bob/)).toBeVisible();
  expect(await screen.findByText("agenticHubLoginSuccess")).toBeVisible();
  expect(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" })).toBeChecked();
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeEnabled();
  expect(publishRelayAgent).not.toHaveBeenCalled();
});

it("keeps account controls available without retrying a failed status query", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  vi.mocked(fetchRelayPublication).mockRejectedValueOnce(new Error("offline"));
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  expect(await screen.findByText("relayStatusError")).toBeVisible();
  expect(screen.queryByRole("button", { name: "relayRefresh" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "agenticHubManageConnection" }));
  expect(screen.getByRole("button", { name: "relayLoginAction" })).toBeEnabled();
  expect(fetchRelayPublication).toHaveBeenCalledTimes(1);
  expect(publishRelayAgent).not.toHaveBeenCalled();
  expect(unpublishRelayAgent).not.toHaveBeenCalled();
});

function renderSignedIn() {
  const client = new QueryClient();
  client.setQueryData(workspaceQueryKeys.authStatus(), {
    authenticated: true,
    user_id: "bob",
    opencsg_base_url: "https://login.test",
    base_url: "https://example.test",
  });
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
}

it.each([
  ["https://example.test", "agenticHubWrongAccount"],
  ["https://previous.test", "agenticHubWrongSite"],
])("protects existing registrations on %s", async (site, label) => {
  vi.mocked(fetchRelayPublication).mockResolvedValue({
    ...initial,
    site,
    configured: false,
    binding_mismatch: true,
    published: true,
    error: "relay status unavailable",
  });
  renderSignedIn();
  expect(await screen.findByText(label)).toBeVisible();
  expect(screen.getByRole("button", { name: "agenticHubDisconnect" })).toBeDisabled();
  await userEvent.click(screen.getByRole("button", { name: "agenticHubManageConnection" }));
  expect(screen.getByText("agenticHubRestoreBinding")).toBeVisible();
  expect(screen.getByText(site)).toBeVisible();
});

vi.mock("@/api/auth", () => ({ fetchAuthStatus: vi.fn(), beginAuthLogin: vi.fn(), logoutAuth: vi.fn() }));
vi.mock("@/shared/platform/externalNavigation", () => ({
  prepareOAuthNavigation: () => ({ open: async () => true, close: vi.fn() }),
}));
const translate = ((key: string) => key) as TranslateFn;
function LoginHarness() {
  const auth = useAuthController(translate);
  return (
    <AgenticHubChannel
      controller={useRelayPublication("agent-alpha", auth.logout)}
      agentName="Alpha"
      readOnlySupported
      t={translate}
      onLogin={() => {
        void auth.login();
        return false;
      }}
    />
  );
}
function renderLogin() {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <LoginHarness />
    </QueryClientProvider>,
  );
}
it("restores the same channel after a full OAuth navigation without auto-connecting", async () => {
  const user = userEvent.setup();
  vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: false });
  vi.mocked(beginAuthLogin).mockResolvedValue({ login_url: "https://example.test/login" });
  const first = renderLogin();
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  await user.click(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" }));
  await user.click(screen.getByRole("switch"));
  await user.click(screen.getByRole("button", { name: "relayLoginAction" }));

  expect(sessionStorage.getItem(RELAY_LOGIN_DRAFT_KEY)).toBeTruthy();
  first.unmount();
  window.history.replaceState(null, "", "/#/agents/agent-alpha?auth_result=success&tab=channels");
  vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: true, user_id: "alice" });
  renderLogin();
  expect(await screen.findByText("agenticHubLoginSuccess")).toBeVisible();
  expect(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" })).toBeChecked();
  expect(screen.getByRole("switch")).not.toBeChecked();
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeEnabled();
  expect(publishRelayAgent).not.toHaveBeenCalled();
  expect(takeRelayLogin()).toBeNull();
  expect(location.hash).toBe("#/agents/agent-alpha?tab=channels");
  await user.keyboard("{Escape}");
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  expect(screen.queryByText("agenticHubLoginSuccess")).toBeNull();
});

it("does not restore a failed login", async () => {
  saveRelayLogin({ agentID: "agent-alpha", settings });
  window.history.replaceState(null, "", "/#/agents/agent-alpha?auth_result=failed&tab=channels");
  vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: false });
  renderLogin();
  expect(await screen.findByRole("button", { name: "agenticHubConnect" })).toBeVisible();
  expect(takeRelayLogin()).toBeNull();
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("does not reopen a cancelled dialog on a later sign-in", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  client.setQueryData(workspaceQueryKeys.authStatus(), { authenticated: false });
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  await user.click(screen.getByRole("button", { name: "relayLoginAction" }));
  await user.click(screen.getByRole("button", { name: "cancel" }));
  client.setQueryData(workspaceQueryKeys.authStatus(), { authenticated: true, user_id: "alice" });
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  expect(screen.queryByText("agenticHubLoginSuccess")).toBeNull();
  expect(publishRelayAgent).not.toHaveBeenCalled();
});

it("discards expired drafts and never applies another agent's choices", async () => {
  sessionStorage.setItem(
    RELAY_LOGIN_DRAFT_KEY,
    JSON.stringify({ agentID: "agent-alpha", settings, savedAt: Date.now() - 11 * 60_000 }),
  );
  expect(takeRelayLogin()).toBeNull();
  saveRelayLogin({ agentID: "agent-beta", settings });
  window.history.replaceState(null, "", "/#/agents/agent-alpha?auth_result=success&tab=channels");
  vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: true, user_id: "alice" });
  renderLogin();
  await userEvent.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  expect(screen.queryByText("agenticHubLoginSuccess")).toBeNull();
  expect(screen.getByRole("radio", { name: "agenticHubStandardMode" })).toBeChecked();
  expect(publishRelayAgent).not.toHaveBeenCalled();
});

it("warns before signing out and refreshes after server-side disconnection", async () => {
  vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: true, user_id: "alice" });
  vi.mocked(logoutAuth).mockImplementationOnce(async () => {
    vi.mocked(fetchRelayPublication).mockResolvedValue(initial);
    return { authenticated: false };
  });
  vi.mocked(fetchRelayPublication).mockResolvedValue({
    ...initial,
    personal: settings,
    published: true,
    error: "offline",
  });
  const user = userEvent.setup();
  renderLogin();
  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  await user.click(await screen.findByRole("button", { name: "agenticHubLogout" }));
  expect(screen.getByRole("dialog")).toHaveTextContent("agenticHubLogoutHint");
  expect(logoutAuth).not.toHaveBeenCalled();
  const readsBeforeLogout = vi.mocked(fetchRelayPublication).mock.calls.length;
  await user.click(screen.getByRole("button", { name: "agenticHubLogout" }));
  expect(await screen.findByRole("button", { name: "relayLoginAction" })).toBeEnabled();
  expect(logoutAuth).toHaveBeenCalledTimes(1);
  expect(unpublishRelayAgent).not.toHaveBeenCalled();
  await waitFor(() => expect(vi.mocked(fetchRelayPublication).mock.calls.length).toBeGreaterThan(readsBeforeLogout));
});

it("saves mode separately from immediate wake changes on the same registration", async () => {
  vi.mocked(fetchRelayPublication).mockResolvedValue({
    ...initial,
    personal: settings,
    published: true,
    error: "offline",
  });
  vi.mocked(updateRelaySettings)
    .mockResolvedValueOnce({ ...settings, keep_awake: false })
    .mockResolvedValueOnce({ execution_mode: "standard", keep_awake: false });
  renderSignedIn();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  const save = screen.getByRole("button", { name: "agenticHubSave" });
  expect(save).toBeDisabled();
  await user.click(screen.getByRole("radio", { name: "agenticHubStandardMode" }));
  expect(save).toBeEnabled();
  expect(updateRelaySettings).not.toHaveBeenCalled();
  await user.click(screen.getByRole("switch"));
  expect(await screen.findByText("agenticHubWakeUpdated")).toBeVisible();
  expect(updateRelaySettings).toHaveBeenCalledWith("agent-alpha", { keep_awake: false });
  expect(save).toBeEnabled();
  await user.click(save);
  expect(await screen.findByText("agenticHubSettingsUpdated")).toBeVisible();
  expect(updateRelaySettings).toHaveBeenLastCalledWith("agent-alpha", { execution_mode: "standard" });
  expect(save).toBeDisabled();
  expect(screen.getByRole("switch")).not.toBeChecked();
  expect(unpublishRelayAgent).not.toHaveBeenCalled();
  expect(publishRelayAgent).not.toHaveBeenCalled();
  expect(logoutAuth).not.toHaveBeenCalled();
});

it("rolls back the wake switch on failure and keeps the saved mode on cancel", async () => {
  vi.mocked(fetchRelayPublication).mockResolvedValue({ ...initial, personal: settings, published: true });
  vi.mocked(updateRelaySettings).mockRejectedValue(new Error("failed"));
  renderSignedIn();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  await user.click(screen.getByRole("switch"));
  expect(await screen.findByText("agenticHubSaveFailed")).toBeVisible();
  expect(screen.getByRole("switch")).toBeChecked();
  await user.click(screen.getByRole("radio", { name: "agenticHubStandardMode" }));
  await user.click(screen.getByRole("button", { name: "agenticHubSave" }));
  expect(await screen.findByText("agenticHubSaveFailed")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "cancel" }));
  await user.click(screen.getByRole("button", { name: "agenticHubManageConnection" }));
  expect(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" })).toBeChecked();
});

it("explains how to recover a stopped executor", async () => {
  vi.mocked(fetchRelayPublication).mockResolvedValue({
    ...initial,
    published: true,
    personal: settings,
    reconnect_required: true,
    error: "relay status unavailable",
  });
  renderSignedIn();
  expect(await screen.findByText("agenticHubReconnectRequired")).toBeVisible();
  expect(screen.queryByText("relayStatusError")).toBeNull();
  expect(screen.getByRole("button", { name: "agenticHubDisconnect" })).toBeEnabled();
});

it("reconciles a pending connection once when opening management", async () => {
  vi.mocked(fetchRelayPublication)
    .mockResolvedValueOnce({ ...initial, pending: true, can_unpublish: true })
    .mockResolvedValue({
      ...initial,
      published: true,
      personal: settings,
      agent: { id: "a", status: "online", busy: false },
    });
  renderSignedIn();
  await userEvent.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  expect((await screen.findAllByText("relayConnectedOnline")).length).toBeGreaterThan(0);
  expect(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" })).toBeChecked();
  expect(fetchRelayPublication).toHaveBeenCalledTimes(2);
});

it("allows a status-only refresh if opening management still returns pending", async () => {
  const pending = {
    ...initial,
    pending: true,
    can_unpublish: true,
    personal: settings,
    error: "community subscription update pending; retry publishing",
  };
  vi.mocked(fetchRelayPublication)
    .mockResolvedValueOnce(pending)
    .mockResolvedValueOnce(pending)
    .mockResolvedValue({
      ...initial,
      published: true,
      personal: settings,
      agent: { id: "a", status: "online", busy: false },
    });
  renderSignedIn();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  const refresh = await screen.findByRole("button", { name: "agenticHubRefreshStatus" });
  expect(screen.getAllByText("agenticHubConnectionPending").length).toBeGreaterThan(0);
  expect(fetchRelayPublication).toHaveBeenCalledTimes(2);
  await user.click(refresh);
  expect((await screen.findAllByText("relayConnectedOnline")).length).toBeGreaterThan(0);
  expect(screen.queryByRole("button", { name: "agenticHubRefreshStatus" })).toBeNull();
  expect(screen.getByRole("radio", { name: "agenticHubStandardMode" })).toBeEnabled();
  expect(fetchRelayPublication).toHaveBeenCalledTimes(3);
  expect(publishRelayAgent).not.toHaveBeenCalled();
  expect(unpublishRelayAgent).not.toHaveBeenCalled();
  expect(updateRelaySettings).not.toHaveBeenCalled();
});

it("reconciles a failed connect before allowing another attempt", async () => {
  let finish!: (data: typeof initial & { pending: boolean; can_unpublish: boolean }) => void;
  vi.mocked(fetchRelayPublication)
    .mockResolvedValueOnce(initial)
    .mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
  vi.mocked(publishRelayAgent).mockRejectedValueOnce(new Error("community sync failed"));
  renderSignedIn();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  const connect = screen.getByRole("button", { name: "agenticHubConnectAction" });
  await user.click(connect);
  expect(fetchRelayPublication).toHaveBeenCalledTimes(2);
  expect(connect).toBeDisabled();
  finish({ ...initial, pending: true, can_unpublish: true });
  expect(await screen.findByRole("button", { name: "agenticHubRefreshStatus" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: "agenticHubConnectAction" })).toBeNull();
  await user.keyboard("{Escape}");
  expect(screen.getByRole("button", { name: "agenticHubDisconnect" })).toBeEnabled();
  expect(publishRelayAgent).toHaveBeenCalledTimes(1);
});

it("recovers in the open dialog when both initial status lookups fail without cached data", async () => {
  vi.mocked(fetchRelayPublication)
    .mockRejectedValueOnce(new Error("offline"))
    .mockRejectedValueOnce(new Error("still offline"))
    .mockResolvedValueOnce({
      ...initial,
      published: true,
      personal: settings,
      agent: { id: "a", status: "online", busy: false },
    });
  renderSignedIn();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  const retry = await screen.findByRole("button", { name: "agenticHubRefreshStatus" });
  expect(fetchRelayPublication).toHaveBeenCalledTimes(2);
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeDisabled();
  await user.click(retry);
  expect(await screen.findByRole("button", { name: "agenticHubSave" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "agenticHubRefreshStatus" })).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(fetchRelayPublication).toHaveBeenCalledTimes(3);
  expect(publishRelayAgent).not.toHaveBeenCalled();
  expect(unpublishRelayAgent).not.toHaveBeenCalled();
  expect(updateRelaySettings).not.toHaveBeenCalled();
});

it("shows a Scion credential error for an already registered worker", async () => {
  const { scionPublication, changeScionPublication } = await import("@/api/scionRegistry");
  const { scionRepositories } = await import("@/api/scionRooms");
  vi.mocked(scionPublication).mockResolvedValue({
    owner: "alice",
    registered: true,
    enabled: false,
    running: false,
    repo_scope_mode: "selected_repos",
    repos: ["acme/demo"],
    agent: {
      agent_id: "remote",
      display_name: "Alpha",
      canonical_name: "user/alice/alpha",
      namespace: "user/alice",
      created_by: "alice",
      description: "",
      favorite: false,
      capacity: { online_workers: 0, schedulable_slots: 0 },
      intake: { state: "accepting" },
      repo_scope_policy: { mode: "selected_repos" },
      version_detail: {},
    },
  });
  vi.mocked(scionRepositories).mockResolvedValue({ repos: ["acme/demo"], truncated: false });
  vi.mocked(changeScionPublication).mockRejectedValueOnce({ code: "scion_worker_credential_failed" });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "scionManage" }));
  await user.click(await screen.findByRole("button", { name: "scionWorkerStart" }));
  expect(screen.getByRole("combobox", { name: "scionRepo" })).toBeVisible();
  expect(await screen.findByText("scionWorkerCredentialFailed")).toBeVisible();
  expect(screen.queryByText("scionRegistryFailed")).not.toBeInTheDocument();
  expect(changeScionPublication).toHaveBeenCalledWith("agent-alpha", { enabled: true });
});

it("defaults new Scion registrations to the whole namespace without loading individual repositories", async () => {
  const { scionPublication, changeScionPublication } = await import("@/api/scionRegistry");
  const { scionRepositories } = await import("@/api/scionRooms");
  vi.mocked(scionPublication).mockResolvedValue({ owner: "alice", registered: false, enabled: false, running: false });
  vi.mocked(scionRepositories).mockClear();
  vi.mocked(changeScionPublication).mockResolvedValue({
    owner: "alice",
    registered: true,
    running: true,
    enabled: true,
    repo_scope_mode: "namespace_all",
    repos: [],
    agent: {
      agent_id: "remote",
      display_name: "Alpha",
      canonical_name: "user/alice/alpha",
      namespace: "user/alice",
      created_by: "alice",
      description: "",
      favorite: false,
      capacity: { online_workers: 1, schedulable_slots: 1 },
      intake: { state: "accepting" },
      repo_scope_policy: { mode: "namespace_all" },
      version_detail: {},
    },
  });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(screen.getByRole("button", { name: "scionManage" }));
  const publish = await screen.findByRole("button", { name: "scionPublish" });
  expect(publish).toBeEnabled();
  expect(screen.queryByRole("combobox", { name: "scionRepo" })).toBeNull();
  expect(scionRepositories).not.toHaveBeenCalled();
  await user.click(publish);
  expect(changeScionPublication).toHaveBeenCalledWith("agent-alpha", {
    namespace: "user/alice",
    repo_scope_mode: "namespace_all",
    repos: [],
  });
  expect(await screen.findByText("scionRegistered")).toBeVisible();
  expect(publishRelayAgent).not.toHaveBeenCalled();
});
