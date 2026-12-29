import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { scionNamespaces, scionPublication, changeScionPublication } from "@/api/scionRegistry";
import { scionRepositories } from "@/api/scionRooms";
import { ScionPublication } from "./ScionPublication";

vi.mock("@/api/scionRegistry", () => ({
  scionPublication: vi.fn(),
  scionNamespaces: vi.fn(),
  changeScionPublication: vi.fn(),
}));
vi.mock("@/api/scionRooms", () => ({ scionRepositories: vi.fn() }));
beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(scionNamespaces).mockResolvedValue({ namespaces: ["acme"] });
  vi.mocked(scionPublication).mockResolvedValue({ owner: "alice", registered: false, enabled: false, running: false });
  vi.mocked(scionRepositories).mockResolvedValue({ repos: ["alice/project", "acme/demo"], truncated: false });
});

function Harness() {
  return <ScionPublication agentID="agent-alpha" agentName="Alpha" supported t={(key) => key} />;
}

it("shows a Scion credential error for an already registered worker", async () => {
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
      visibility: "private",
      created_by: "alice",
      description: "",
      favorite: false,
      capacity: { online_workers: 0, schedulable_slots: 0 },
      intake: { state: "accepting" },
      repo_scope_policy: { mode: "selected_repos" },
      version_detail: {},
    },
  });
  vi.mocked(changeScionPublication).mockRejectedValueOnce({ code: "scion_worker_credential_failed" });
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "scionManage" }));
  await user.click(await screen.findByRole("button", { name: "scionWorkerStart" }));
  expect(screen.getByRole("combobox", { name: "scionRepo" })).toBeVisible();
  expect(await screen.findByText("scionWorkerCredentialFailed")).toBeVisible();
  expect(screen.queryByText("scionRegistryFailed")).not.toBeInTheDocument();
  expect(changeScionPublication).toHaveBeenCalledWith("agent-alpha", { enabled: true });
});

it("defaults new Scion registrations to the whole namespace without loading individual repositories", async () => {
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
      visibility: "private",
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
  await user.click(await screen.findByRole("button", { name: "scionConnect" }));
  const publish = await screen.findByRole("button", { name: "scionConnectAction" });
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
});

it("selects repositories in the chosen namespace and clears stale choices when switching", async () => {
  const user = userEvent.setup();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Harness />
    </QueryClientProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "scionConnect" }));
  await user.click(screen.getByRole("radio", { name: "scionScopeSelected" }));
  await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
  await user.click(await screen.findByRole("option", { name: "alice/project" }));
  await user.click(screen.getByRole("combobox", { name: "scionNamespace" }));
  await user.click(await screen.findByRole("option", { name: "acme" }));
  expect(screen.getByRole("button", { name: "scionConnectAction" })).toBeDisabled();
  await user.click(screen.getByRole("combobox", { name: "scionRepo" }));
  expect(screen.queryByRole("option", { name: "alice/project" })).toBeNull();
  await user.click(await screen.findByRole("option", { name: "acme/demo" }));
  expect(screen.getByRole("button", { name: "scionConnectAction" })).toBeEnabled();
  await user.keyboard("{Escape}");
  expect(changeScionPublication).not.toHaveBeenCalled();
});
