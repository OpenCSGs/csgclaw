import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { checkRelaySite, fetchRelayPublication, publishRelayAgent, unpublishRelayAgent } from "@/api/relay";
import { useRelayPublication } from "@/hooks/workspace/useRelayPublication";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { TranslateFn } from "@/models/conversations";
import { AgenticHubChannel } from "./AgenticHubChannel";

vi.mock("@/api/relay", () => ({
  fetchRelayPublication: vi.fn(),
  checkRelaySite: vi.fn(),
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
  vi.mocked(checkRelaySite).mockResolvedValue({ result: "available" });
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
  expect(await screen.findByText("agenticHubAvailable")).toBeVisible();
  expect(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" })).toBeChecked();
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeEnabled();
  expect(publishRelayAgent).not.toHaveBeenCalled();
});

it("retries only the status query after a failure", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  vi.mocked(fetchRelayPublication).mockRejectedValueOnce(new Error("offline"));
  render(
    <QueryClientProvider client={client}>
      <Harness />
    </QueryClientProvider>,
  );
  expect(await screen.findByText("relayAutoRetry")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "relayRefresh" }));
  expect(await screen.findByText("agenticHubDisconnected")).toBeVisible();
  expect(fetchRelayPublication).toHaveBeenCalledTimes(2);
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

it("checks the current site only when opening and allows a read-only retry", async () => {
  const user = userEvent.setup();
  vi.mocked(checkRelaySite).mockResolvedValueOnce({ result: "missing" });
  renderSignedIn();
  const open = await screen.findByRole("button", { name: "agenticHubConnect" });
  expect(checkRelaySite).not.toHaveBeenCalled();
  await user.click(open);
  expect(await screen.findByText("agenticHubMissing")).toBeVisible();
  expect(screen.getByText("login.test")).toBeVisible();
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "agenticHubRecheck" }));
  expect(await screen.findByText("agenticHubAvailable")).toBeVisible();
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeEnabled();
  expect(publishRelayAgent).not.toHaveBeenCalled();
});

it("allows an explicit connection when discovery is inconclusive", async () => {
  vi.mocked(checkRelaySite).mockRejectedValueOnce(new Error("timeout"));
  renderSignedIn();
  await userEvent.click(await screen.findByRole("button", { name: "agenticHubConnect" }));
  expect(await screen.findByText("agenticHubUnverified")).toBeVisible();
  expect(screen.getByRole("button", { name: "agenticHubConnectAction" })).toBeEnabled();
});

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
  expect(checkRelaySite).not.toHaveBeenCalled();
});
