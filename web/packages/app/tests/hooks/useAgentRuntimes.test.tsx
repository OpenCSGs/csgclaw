import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fetchAgentRuntimes, installAgentRuntime } from "@/api/agentRuntimes";
import { useAgentRuntimes } from "@/components/business/AgentRuntimeSection/useAgentRuntimes";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import type { TranslateFn } from "@/models/conversations";

vi.mock("@/api/agentRuntimes", () => ({ fetchAgentRuntimes: vi.fn(), installAgentRuntime: vi.fn() }));

const t: TranslateFn = (key) => {
  if (key === "computerRuntimesLoadFailed") {
    return "Failed to load agent runtimes. Please retry.";
  }
  return key;
};

const bundledCodex = {
  name: "codex",
  label: "Codex CLI",
  supported: true,
  installed: true,
  installable: false,
  status: "installed",
  path: "/opt/csgclaw/bin/codex",
};

const claudeCode = {
  name: "claude_code",
  label: "Claude Code",
  supported: false,
  installed: false,
  installable: false,
  status: "coming_soon",
};

function createHarness() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        gcTime: Infinity,
        retry: false,
      },
    },
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  );
  return { queryClient, wrapper };
}

describe("useAgentRuntimes", () => {
  beforeEach(() => {
    vi.mocked(fetchAgentRuntimes).mockReset();
    vi.mocked(installAgentRuntime).mockReset();
  });

  it("installs DSH and updates the runtime catalog", async () => {
    vi.mocked(fetchAgentRuntimes).mockResolvedValue([
      {
        name: "dsh",
        label: "DeepSeek Harness",
        supported: true,
        installed: false,
        installable: true,
        status: "missing",
      },
    ]);
    vi.mocked(installAgentRuntime).mockImplementation(async (_name, onProgress) => {
      onProgress?.({
        name: "dsh",
        status: "running",
        stage: "installing_packages",
        activityCount: 42,
        startedAt: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      });
      return {
        name: "dsh",
        label: "DeepSeek Harness",
        supported: true,
        installed: true,
        installable: true,
        status: "installed",
        path: "/home/test/.local/bin/dsh",
      };
    });
    const { wrapper } = createHarness();
    const { result } = renderHook(() => useAgentRuntimes(t), { wrapper });

    await waitFor(() => expect(result.current.runtimes).toHaveLength(1));
    await act(() => result.current.install("dsh"));

    expect(installAgentRuntime).toHaveBeenCalledWith("dsh", expect.any(Function), { force: false });
    expect(result.current.installProgress).toMatchObject({
      stage: "installing_packages",
      activityCount: 42,
    });
    expect(result.current.runtimes[0]).toMatchObject({
      installed: true,
      path: "/home/test/.local/bin/dsh",
    });
  });

  it("passes an explicit force flag for reinstalls", async () => {
    vi.mocked(fetchAgentRuntimes).mockResolvedValue([
      {
        name: "dsh",
        label: "DeepSeek Harness",
        supported: true,
        installed: true,
        installable: true,
        status: "installed",
        path: "/home/test/.local/bin/dsh",
        version: "0.2.2-rc.5",
      },
    ]);
    vi.mocked(installAgentRuntime).mockResolvedValue({
      name: "dsh",
      label: "DeepSeek Harness",
      supported: true,
      installed: true,
      installable: true,
      status: "installed",
      path: "/home/test/.local/bin/dsh",
      version: "0.2.2-rc.5",
    });
    const { wrapper } = createHarness();
    const { result } = renderHook(() => useAgentRuntimes(t), { wrapper });

    await waitFor(() => expect(result.current.runtimes).toHaveLength(1));
    await act(() => result.current.install("dsh", true));

    expect(installAgentRuntime).toHaveBeenCalledWith("dsh", expect.any(Function), { force: true });
  });

  it("loads the bundled runtime and refreshes bootstrap readiness", async () => {
    vi.mocked(fetchAgentRuntimes).mockResolvedValue([bundledCodex, claudeCode]);
    const { queryClient, wrapper } = createHarness();
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
    const { result } = renderHook(() => useAgentRuntimes(t), { wrapper });

    await waitFor(() => expect(result.current.runtimes).toHaveLength(2));
    expect(result.current.runtimes.find((runtime) => runtime.name === "codex")).toMatchObject({
      installed: true,
      installable: false,
      path: "/opt/csgclaw/bin/codex",
    });
    await waitFor(() => expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceQueryKeys.bootstrapConfig() }));
  });

  it("surfaces load failures and supports an explicit status refresh", async () => {
    vi.mocked(fetchAgentRuntimes)
      .mockRejectedValueOnce(new Error("runtime service unavailable"))
      .mockResolvedValueOnce([bundledCodex, claudeCode]);
    const { wrapper } = createHarness();
    const { result } = renderHook(() => useAgentRuntimes(t), { wrapper });

    await waitFor(() => expect(result.current.error).toBe("runtime service unavailable"));
    await result.current.refresh();
    await waitFor(() => expect(result.current.runtimes).toHaveLength(2));
  });
});
