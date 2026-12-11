import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { SkillUpdateDialog } from "@/components/business/SkillUpdateDialog/SkillUpdateDialog";
import { resetAgentSkillHealthForTests, useAgentSkillHealth } from "@/hooks/workspace/useAgentSkillHealth";
import { fetchAgentSkillHealth } from "@/api/agents";
import { applySkillUpdates, previewSkillUpdate } from "@/api/skills";

vi.mock("@/api/skills", () => ({
  applySkillUpdates: vi.fn(),
  previewSkillUpdate: vi.fn(),
}));

vi.mock("@/api/agents", () => ({
  fetchAgentSkillHealth: vi.fn(),
}));

vi.mock("@/hooks/workspace/useSkillUpdates", () => ({
  skillUpdatesQueryKey: ["workspace", "skill-updates"],
}));

const t = (key: string) => key;

// The badge is rendered by the real hook, so the only mocked seam is the batch
// HTTP call: the component chain (hook -> snapshot -> row -> dialog) stays real.
function AgentSkillBadge() {
  const skillErrors = useAgentSkillHealth().get("agent-demo") ?? [];
  return <div>{skillErrors.length ? <span role="status">agentSkillErrorsBadge {skillErrors.length}</span> : null}</div>;
}

function Harness() {
  return (
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <AgentSkillBadge />
      <SkillUpdateDialog names={["demo"]} t={t} onClose={() => undefined} />
    </QueryClientProvider>
  );
}

function mockPreview() {
  vi.mocked(previewSkillUpdate).mockResolvedValue({
    name: "demo",
    available: true,
    localVersion: "1",
    latestVersion: "2",
    commit: "abc123",
    publishedAt: "",
    checkedAt: "",
    sourceUrl: "",
    remotePath: "",
    state: "outdated",
    targets: [{ id: "release", name: "release", version: "2", state: "outdated", changes: [{ path: "SKILL.md" }] }],
  } as never);
}

describe("SkillUpdateDialog badge sync", () => {
  beforeEach(() => {
    resetAgentSkillHealthForTests();
    vi.mocked(fetchAgentSkillHealth).mockReset();
    vi.mocked(applySkillUpdates).mockReset();
    vi.mocked(previewSkillUpdate).mockReset();
    vi.mocked(fetchAgentSkillHealth)
      .mockResolvedValueOnce({
        "agent-demo": [{ id: "demo", name: "demo", error: "invalid_metadata" }],
      })
      .mockResolvedValue({});
  });

  it("removes the rendered badge after a successful update", async () => {
    mockPreview();
    vi.mocked(applySkillUpdates).mockResolvedValue({
      results: [{ name: "demo", targetId: "release", targetName: "release", status: "updated" }],
    } as never);

    render(<Harness />);

    expect(await screen.findByText(/agentSkillErrorsBadge 1/)).toBeTruthy();
    fireEvent.click(await screen.findByText("skillUpdatesConfirmUpdate"));

    await waitFor(() => expect(screen.queryByText(/agentSkillErrorsBadge/)).toBeNull());
  });

  it("clears the badge even when the update request fails", async () => {
    mockPreview();
    vi.mocked(applySkillUpdates).mockRejectedValue({ code: "skill_update_failed" });

    render(<Harness />);

    expect(await screen.findByText(/agentSkillErrorsBadge 1/)).toBeTruthy();
    fireEvent.click(await screen.findByText("skillUpdatesConfirmUpdate"));

    // The request failed, but the metadata may already have changed, so the
    // finally block must still publish an empty snapshot.
    await waitFor(() => expect(screen.queryByText(/agentSkillErrorsBadge/)).toBeNull());
  });
});
