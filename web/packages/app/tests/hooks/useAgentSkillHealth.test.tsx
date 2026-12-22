import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchAgentSkillHealth } from "@/api/agents";
import type { AgentSkillSummary } from "@/api/agents";
import {
  invalidateAgentSkillHealth,
  resetAgentSkillHealthForTests,
  useAgentSkillHealth,
} from "@/hooks/workspace/useAgentSkillHealth";

vi.mock("@/api/agents", () => ({ fetchAgentSkillHealth: vi.fn() }));

const brokenSkill: AgentSkillSummary = {
  id: "broken",
  name: "broken",
  enabled: true,
  error: "invalid_metadata",
};

describe("useAgentSkillHealth", () => {
  beforeEach(() => {
    // The snapshot is module-scoped, so every case must drop it explicitly.
    resetAgentSkillHealthForTests();
    vi.mocked(fetchAgentSkillHealth).mockReset();
    vi.restoreAllMocks();
  });

  it("keeps only skills with errors in the batch health map", async () => {
    vi.mocked(fetchAgentSkillHealth).mockResolvedValue({
      "agent-a": [brokenSkill],
      "agent-b": [{ id: "fine", name: "fine", enabled: true }],
    });

    const { result } = renderHook(() => useAgentSkillHealth());

    await waitFor(() => expect(result.current.get("agent-a")).toEqual([brokenSkill]));
    expect(result.current.has("agent-b")).toBe(false);
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1);
  });

  it("sends one request no matter how many rows mount at once", async () => {
    vi.mocked(fetchAgentSkillHealth).mockResolvedValue({ "agent-a": [brokenSkill] });

    const hooks = Array.from({ length: 50 }, () => renderHook(() => useAgentSkillHealth()));

    await waitFor(() => expect(hooks[0].result.current.get("agent-a")).toEqual([brokenSkill]));
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1);
  });

  it("refetches and notifies consumers after a skill changes", async () => {
    vi.mocked(fetchAgentSkillHealth).mockResolvedValueOnce({ "agent-a": [brokenSkill] });
    const { result } = renderHook(() => useAgentSkillHealth());
    await waitFor(() => expect(result.current.get("agent-a")).toEqual([brokenSkill]));

    vi.mocked(fetchAgentSkillHealth).mockResolvedValueOnce({});
    act(() => {
      invalidateAgentSkillHealth();
    });

    await waitFor(() => expect(result.current.size).toBe(0));
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(2);
  });

  it("drops a response that was in flight when the snapshot was invalidated", async () => {
    let resolveStale: (value: Record<string, AgentSkillSummary[]>) => void = () => undefined;
    vi.mocked(fetchAgentSkillHealth).mockReturnValueOnce(
      new Promise((resolve) => {
        resolveStale = resolve;
      }),
    );
    const { result } = renderHook(() => useAgentSkillHealth());
    await waitFor(() => expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1));

    vi.mocked(fetchAgentSkillHealth).mockResolvedValueOnce({ "agent-b": [brokenSkill] });
    act(() => {
      invalidateAgentSkillHealth();
    });
    // The stale request is not duplicated: the hook empties immediately and the
    // refresh reuses the in-flight request, then runs one follow-up.
    expect(result.current.size).toBe(0);
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveStale({ "agent-a": [brokenSkill] });
      await Promise.resolve();
    });
    // The pre-invalidation payload is discarded and the follow-up republishes.
    await waitFor(() => expect(result.current.get("agent-b")).toEqual([brokenSkill]));
    expect(result.current.has("agent-a")).toBe(false);
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(2);
  });

  it("stays empty when an older backend does not serve the batch endpoint", async () => {
    vi.mocked(fetchAgentSkillHealth).mockRejectedValue(new Error("404 Not Found"));

    const { result } = renderHook(() => useAgentSkillHealth());
    await waitFor(() => expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1));
    expect(result.current.size).toBe(0);

    // A failing endpoint backs off instead of retrying on every mount.
    renderHook(() => useAgentSkillHealth());
    await Promise.resolve();
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1);
  });

  it("refreshes an expired snapshot on mount", async () => {
    const now = vi.spyOn(Date, "now");
    now.mockReturnValue(1_000);
    vi.mocked(fetchAgentSkillHealth).mockResolvedValueOnce({ "agent-a": [brokenSkill] });
    renderHook(() => useAgentSkillHealth());
    await waitFor(() => expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(1));

    now.mockReturnValue(1_000 + 61_000);
    vi.mocked(fetchAgentSkillHealth).mockResolvedValueOnce({});
    const { result } = renderHook(() => useAgentSkillHealth());

    await waitFor(() => expect(result.current.size).toBe(0));
    expect(fetchAgentSkillHealth).toHaveBeenCalledTimes(2);
  });
});
