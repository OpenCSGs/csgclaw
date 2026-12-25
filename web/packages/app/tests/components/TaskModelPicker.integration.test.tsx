import { useState } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createQueryWrapper } from "../helpers/queryClient";
import { TaskConfigurationToolbar } from "@/components/business/TaskConfigurationToolbar";
import { WorkspaceControllerProvider } from "@/hooks/workspace";
import type { WorkspaceController } from "@/hooks/workspace";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import { useWorkspaceModelProviderCatalog } from "@/hooks/workspace/useWorkspaceModelProviderCatalog";
import { checkModelProvider, fetchModelProviders, type ModelProviderCheckResult } from "@/api/modelProviders";
import { normalizeModelProviderCatalog, type ModelProviderCatalog } from "@/models/modelProviders";
import type { TaskConfiguration } from "@/models/taskConfiguration";

vi.mock("@/api/modelProviders", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/modelProviders")>()),
  checkModelProvider: vi.fn(),
  fetchModelProviders: vi.fn(),
}));

function makeCatalog(
  provider: { id: string; display_name: string; models: string[] },
  lastCheckedAt = "2026-12-24T10:00:00Z",
): ModelProviderCatalog {
  return normalizeModelProviderCatalog({
    providers: [{ status: "connected", last_checked_at: lastCheckedAt, ...provider }],
  });
}

function pendingResponse<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function RealCatalogHarness() {
  const [configuration, setConfiguration] = useState<TaskConfiguration>({
    model_provider_id: "openai",
    model_id: "gpt-old",
  });
  const catalog = useWorkspaceModelProviderCatalog();
  const controller = {
    ready: true,
    modelProvidersLoaded: !catalog.modelProvidersQuery.isPending,
    t: (key: string) => key,
    sidebarProps: { locale: "en", onCreateModelProvider: vi.fn() },
    modelProviders: catalog.modelProvidersQuery.data ?? null,
    openAgentSettings: vi.fn(),
    checkWorkspaceModelProvider: catalog.checkWorkspaceModelProvider,
  } as unknown as WorkspaceController;
  return (
    <>
      <button type="button" onClick={() => void catalog.refreshWorkspaceModelProviders()}>
        refresh-catalog
      </button>
      <WorkspaceControllerProvider controller={controller}>
        <TaskConfigurationToolbar
          agent={{
            id: "agent-test",
            name: "Test",
            runtime_kind: "codex",
            model_config: { model_id: "default-model" },
          }}
          configuration={configuration}
          onChange={async (next) => setConfiguration(next)}
        />
      </WorkspaceControllerProvider>
    </>
  );
}

afterEach(() => {
  vi.mocked(fetchModelProviders).mockReset();
  vi.mocked(checkModelProvider).mockReset();
});

describe("TaskModelPicker with the real workspace catalog hook", () => {
  it("marks the removed model unavailable while a concurrent check only schedules a refetch", async () => {
    const initial = makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] });
    const concurrent = makeCatalog({ id: "openai", display_name: "OpenAI (edited)", models: ["gpt-old"] });
    const refreshed = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      "2026-12-24T11:00:00Z",
    );
    const checkedProvider = refreshed.providers[0];
    const check = pendingResponse<ModelProviderCheckResult>();
    const reconciliation = pendingResponse<ModelProviderCatalog>();
    vi.mocked(fetchModelProviders)
      .mockResolvedValueOnce(initial)
      .mockResolvedValueOnce(concurrent)
      .mockReturnValueOnce(reconciliation.promise);
    vi.mocked(checkModelProvider).mockReturnValueOnce(check.promise);

    const { client, wrapper } = createQueryWrapper();
    render(<RealCatalogHarness />, { wrapper });
    await waitFor(() => expect(client.getQueryData(workspaceQueryKeys.modelProviders())).toEqual(initial));

    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });
    fireEvent.click(trigger);
    expect(checkModelProvider).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("button", { name: "refresh-catalog" }));
    await waitFor(() => expect(client.getQueryData(workspaceQueryKeys.modelProviders())).toEqual(concurrent));

    await act(async () => {
      check.resolve({
        id: "openai",
        status: "connected",
        models: ["gpt-new"],
        last_checked_at: "2026-12-24T11:00:00Z",
        provider: checkedProvider,
      });
    });

    await waitFor(() => expect(trigger).toHaveTextContent("iaModelUnavailableTag"));
    expect(fetchModelProviders).toHaveBeenCalledTimes(3);
    expect(client.getQueryData(workspaceQueryKeys.modelProviders())).toEqual(concurrent);

    await act(async () => {
      reconciliation.resolve(refreshed);
    });
    await waitFor(() => expect(client.getQueryData(workspaceQueryKeys.modelProviders())).toEqual(refreshed));
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");
  });
});
