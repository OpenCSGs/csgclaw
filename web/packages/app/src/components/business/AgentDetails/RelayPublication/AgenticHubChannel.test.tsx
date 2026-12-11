import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { fetchRelayPublication, publishRelayAgent, unpublishRelayAgent } from "@/api/relay";
import { useRelayPublication } from "@/hooks/workspace/useRelayPublication";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { TranslateFn } from "@/models/conversations";
import { AgenticHubChannel } from "./AgenticHubChannel";

vi.mock("@/api/relay", () => ({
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

function Harness() {
  return (
    <AgenticHubChannel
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
  expect(screen.getByText("agenticHubSiteBound")).toBeInTheDocument();
  expect(screen.getByRole("radio", { name: "agenticHubOnlyMyAccount" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "agenticHubOrganizationUnavailable" })).toBeDisabled();
  expect(screen.getByRole("switch")).toBeChecked();
  await user.click(screen.getByRole("radio", { name: "agenticHubReadOnlyMode" }));
  await user.click(screen.getByRole("button", { name: "agenticHubConnectAction" }));
  expect(publishRelayAgent).toHaveBeenCalledWith("agent-alpha", settings);

  await user.click(await screen.findByRole("button", { name: "agenticHubManageConnection" }));
  expect(screen.getByText("agenticHubPersonalUsage")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "cancel" }));
  await user.click(screen.getByRole("button", { name: "agenticHubDisconnect" }));
  await user.click(screen.getByRole("button", { name: "agenticHubDisconnect" }));
  expect(unpublishRelayAgent).toHaveBeenCalledWith("agent-alpha");
});
