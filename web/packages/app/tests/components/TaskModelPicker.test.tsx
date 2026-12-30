import { useState } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createQueryWrapper } from "../helpers/queryClient";
import { TaskConfigurationToolbar } from "@/components/business/TaskConfigurationToolbar";
import { WorkspaceControllerProvider } from "@/hooks/workspace";
import type { WorkspaceController } from "@/hooks/workspace";
import type { ModelProviderCheckResult } from "@/api/modelProviders";
import { normalizeModelProviderCatalog, type ModelProvider, type ModelProviderCatalog } from "@/models/modelProviders";
import type { TaskConfiguration } from "@/models/taskConfiguration";

type ProviderSpec = {
  id: string;
  display_name: string;
  models: string[];
  status?: string;
  last_checked_at?: string;
};
type CheckOutcome = {
  check: ModelProviderCheckResult;
  savedProvider?: ModelProvider;
  catalog?: ModelProviderCatalog;
};
type CheckResponse = { check: ModelProviderCheckResult; savedProvider?: ModelProvider };

function makeCatalog(...providers: ProviderSpec[]): ModelProviderCatalog {
  return normalizeModelProviderCatalog({
    providers: providers.map((provider) => ({
      status: "connected",
      last_checked_at: "2026-12-24T10:00:00Z",
      ...provider,
    })),
  });
}

function providerFrom(catalog: ModelProviderCatalog, id: string): ModelProvider {
  const provider = catalog.providers.find((item) => item.id === id);
  if (!provider) throw new Error(`missing provider ${id}`);
  return provider;
}

function successOutcome(
  id: string,
  models: string[],
  catalog: ModelProviderCatalog = makeCatalog({ id, display_name: id, models }),
): CheckOutcome {
  const provider = providerFrom(catalog, id);
  return {
    check: { id, status: "connected", models, provider },
    savedProvider: provider,
    catalog,
  };
}

function pendingResponse<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}

function stubIntersectionObserver() {
  const observers: Array<{ callback: IntersectionObserverCallback; targets: HTMLElement[] }> = [];
  class FakeIntersectionObserver {
    root = null;
    rootMargin = "";
    thresholds = [];
    constructor(callback: IntersectionObserverCallback) {
      this.record = { callback, targets: [] };
      observers.push(this.record);
    }
    private record: { callback: IntersectionObserverCallback; targets: HTMLElement[] };
    observe(target: Element) {
      this.record.targets.push(target as HTMLElement);
    }
    unobserve() {}
    disconnect() {}
    takeRecords() {
      return [];
    }
  }
  vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
  return observers;
}

function setupPicker({
  initialCatalog,
  configuration = { model_provider_id: "openai", model_id: "gpt-old" },
  checkImpl,
}: {
  initialCatalog: ModelProviderCatalog;
  configuration?: TaskConfiguration;
  checkImpl: (providerID: string, signal?: AbortSignal) => Promise<CheckOutcome>;
}) {
  const onChange = vi.fn().mockResolvedValue(undefined);
  let setCatalogState: ((catalog: ModelProviderCatalog) => void) | null = null;
  const checkWorkspaceModelProvider = vi.fn(
    async (providerID: string, _payload: unknown, options?: { signal?: AbortSignal }): Promise<CheckResponse> => {
      const outcome = await checkImpl(providerID, options?.signal);
      if (options?.signal?.aborted) {
        throw new DOMException("Aborted", "AbortError");
      }
      if (outcome.catalog) setCatalogState?.(outcome.catalog);
      return { check: outcome.check, savedProvider: outcome.savedProvider };
    },
  );

  function Harness() {
    const [modelProviders, setModelProviders] = useState(initialCatalog);
    const [current, setCurrent] = useState(configuration);
    setCatalogState = setModelProviders;
    const controller = {
      ready: true,
      modelProvidersLoaded: true,
      t: (key: string) => key,
      sidebarProps: { locale: "en", onCreateModelProvider: vi.fn() },
      modelProviders,
      openAgentSettings: vi.fn(),
      checkWorkspaceModelProvider,
    } as unknown as WorkspaceController;
    return (
      <WorkspaceControllerProvider controller={controller}>
        <TaskConfigurationToolbar
          agent={{
            id: "agent-test",
            name: "Test",
            runtime_kind: "codex",
            model_config: { model_id: "default-model" },
          }}
          configuration={current}
          onChange={async (next) => {
            await onChange(next);
            setCurrent(next);
          }}
        />
      </WorkspaceControllerProvider>
    );
  }

  const rendered = render(<Harness />, { wrapper: createQueryWrapper().wrapper });
  return {
    onChange,
    check: checkWorkspaceModelProvider,
    unmount: rendered.unmount,
    setCatalog: (catalog: ModelProviderCatalog) => {
      act(() => {
        setCatalogState?.(catalog);
      });
    },
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("TaskModelPicker per-group refresh", () => {
  it("shows loading instead of stale options when opened, then renders refreshed models", async () => {
    const deferred = pendingResponse<CheckOutcome>();
    const { check } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      configuration: { model_provider_id: "openai", model_id: "gpt-new" },
      checkImpl: () => deferred.promise,
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);

    expect(check).toHaveBeenCalledTimes(1);
    expect(check).toHaveBeenCalledWith(
      "openai",
      { connect: false, preserve_on_failure: true, discovery_only: true },
      { signal: expect.any(AbortSignal) },
    );
    expect(screen.getByText("iaModelRefreshing")).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /gpt-old/ })).not.toBeInTheDocument();

    await act(async () => {
      deferred.resolve(successOutcome("openai", ["gpt-new"]));
    });

    const option = await screen.findByRole("option", { name: /gpt-new/ });
    expect(screen.queryByRole("option", { name: /gpt-old/ })).not.toBeInTheDocument();
    expect(screen.queryByText("iaModelRefreshing")).not.toBeInTheDocument();
    expect(trigger).not.toHaveTextContent("iaModelUnavailableTag");
    expect(option).toBeInTheDocument();
  });

  it("shows no matches alongside the default option when a refreshed search is empty", async () => {
    setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: async () => successOutcome("openai", ["gpt-new"]),
    });
    fireEvent.click(screen.getByRole("combobox", { name: "iaModelTitle" }));
    await screen.findByRole("option", { name: /gpt-new/ });
    const search = screen.getByRole("combobox", { name: "iaModelSearch" });
    fireEvent.change(search, { target: { value: "no-such-model" } });
    expect(screen.getByText("iaModelEmpty")).toBeVisible();
    expect(screen.getByRole("option", { name: /iaModelFollowAgent/ })).toBeVisible();
    fireEvent.change(search, { target: { value: "" } });
    expect(screen.queryByText("iaModelEmpty")).toBeNull();
  });

  it("keeps the previous options when refresh fails and retries without closing the menu", async () => {
    const first = pendingResponse<CheckOutcome>();
    const retry = pendingResponse<CheckOutcome>();
    let calls = 0;
    const { check } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: () => (++calls === 1 ? first.promise : retry.promise),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);
    await act(async () => {
      first.reject(new Error("network down"));
    });

    const staleLabel = await screen.findByText("iaModelRefreshStaleRetry");
    expect(screen.getByRole("option", { name: /gpt-old/ })).toBeInTheDocument();
    const retryOption = staleLabel.closest('[role="option"]');
    expect(retryOption).not.toBeNull();

    fireEvent.click(retryOption!);

    expect(check).toHaveBeenCalledTimes(2);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("iaModelRefreshing")).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /gpt-old/ })).not.toBeInTheDocument();

    await act(async () => {
      retry.resolve(successOutcome("openai", ["gpt-new"]));
    });
    expect(await screen.findByRole("option", { name: /gpt-new/ })).toBeInTheDocument();
    expect(screen.queryByText("iaModelRefreshStaleRetry")).not.toBeInTheDocument();
  });

  it("keeps the group and its old models when a refresh reports failed", async () => {
    const { check } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: async () => ({
        check: { id: "openai", status: "failed", models: [], message: "upstream unavailable" },
      }),
    });

    fireEvent.click(screen.getByRole("combobox", { name: "iaModelTitle" }));

    expect(await screen.findByText("iaModelRefreshStaleRetry")).toBeInTheDocument();
    expect(screen.getByRole("option", { name: /gpt-old/ })).toBeInTheDocument();
    expect(check).toHaveBeenCalledTimes(1);
  });

  it("marks a removed current model unavailable without auto-saving and allows choosing a replacement", async () => {
    const { onChange } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: async () => successOutcome("openai", ["gpt-new"]),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);

    await screen.findByRole("option", { name: /gpt-new/ });
    expect(trigger).toHaveTextContent("gpt-old");
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");
    expect(screen.getByText("iaModelUnavailable")).toBeInTheDocument();
    expect(onChange).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("option", { name: /gpt-new/ }));
    await waitFor(() =>
      expect(onChange).toHaveBeenCalledWith({
        model_provider_id: "openai",
        model_id: "gpt-new",
        reasoning_effort: "auto",
      }),
    );
  });

  it("aborts an in-flight group request on close and starts a fresh request on reopen", async () => {
    const first = pendingResponse<CheckOutcome>();
    const second = pendingResponse<CheckOutcome>();
    const signals: Array<AbortSignal | undefined> = [];
    const { check } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: (_providerID, signal) => {
        signals.push(signal);
        return signals.length === 1 ? first.promise : second.promise;
      },
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);
    expect(check).toHaveBeenCalledTimes(1);
    expect(signals[0]?.aborted).toBe(false);

    fireEvent.click(trigger);
    expect(signals[0]?.aborted).toBe(true);
    expect(check).toHaveBeenCalledTimes(1);

    fireEvent.click(trigger);
    expect(check).toHaveBeenCalledTimes(2);
    expect(signals[1]?.aborted).toBe(false);

    await act(async () => {
      first.resolve(successOutcome("openai", ["gpt-stale"]));
    });
    await act(async () => {
      second.resolve(successOutcome("openai", ["gpt-new"]));
    });

    expect(await screen.findByRole("option", { name: /gpt-new/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /gpt-stale/ })).not.toBeInTheDocument();
  });

  it("requests another service only when its group becomes visible", async () => {
    const observers = stubIntersectionObserver();
    const initial = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-old"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-old"] },
    );
    const afterOpenAI = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-old"] },
    );
    const afterZhipu = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-new"] },
    );
    const { check } = setupPicker({
      initialCatalog: initial,
      checkImpl: async (providerID) =>
        providerID === "openai"
          ? successOutcome("openai", ["gpt-new"], afterOpenAI)
          : successOutcome("zhipu", ["glm-new"], afterZhipu),
    });

    fireEvent.click(screen.getByRole("combobox", { name: "iaModelTitle" }));
    await act(async () => {});

    expect(check).toHaveBeenCalledTimes(1);
    expect(check).toHaveBeenCalledWith(
      "openai",
      { connect: false, preserve_on_failure: true, discovery_only: true },
      { signal: expect.any(AbortSignal) },
    );
    const observer = observers.at(-1);
    expect(observer?.targets.map((node) => node.dataset.comboboxGroupKey)).toContain("zhipu");
    const zhipuGroup = observer?.targets.find((node) => node.dataset.comboboxGroupKey === "zhipu");
    expect(zhipuGroup).toBeDefined();

    await act(async () => {
      observer!.callback(
        [{ isIntersecting: true, target: zhipuGroup! } as unknown as IntersectionObserverEntry],
        {} as IntersectionObserver,
      );
    });
    await act(async () => {});

    expect(check).toHaveBeenCalledTimes(2);
    expect(check).toHaveBeenLastCalledWith(
      "zhipu",
      { connect: false, preserve_on_failure: true, discovery_only: true },
      { signal: expect.any(AbortSignal) },
    );
    expect(await screen.findByRole("option", { name: /glm-new/ })).toBeInTheDocument();
    expect(await screen.findByRole("option", { name: /gpt-new/ })).toBeInTheDocument();
  });

  it("requests groups hidden by the stale cache when searching for a new model", async () => {
    stubIntersectionObserver();
    const initial = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-old"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-old"] },
    );
    const afterOpenAI = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-old"] },
    );
    const afterZhipu = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      { id: "zhipu", display_name: "Zhipu", models: ["fresh-model"] },
    );
    const { check } = setupPicker({
      initialCatalog: initial,
      configuration: {},
      checkImpl: async (providerID) =>
        providerID === "openai"
          ? successOutcome("openai", ["gpt-new"], afterOpenAI)
          : successOutcome("zhipu", ["fresh-model"], afterZhipu),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);
    expect(check).not.toHaveBeenCalled();

    fireEvent.change(screen.getByRole("combobox", { name: "iaModelSearch" }), {
      target: { value: "fresh-model" },
    });

    await waitFor(() => expect(check).toHaveBeenCalledTimes(2));
    expect(await screen.findByRole("option", { name: /fresh-model/ })).toBeInTheDocument();
  });

  it("keeps the unavailable marker after closing and while rechecking", async () => {
    const first = pendingResponse<CheckOutcome>();
    const second = pendingResponse<CheckOutcome>();
    let calls = 0;
    setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: () => (++calls === 1 ? first.promise : second.promise),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);
    await act(async () => {
      first.resolve(successOutcome("openai", ["gpt-new"]));
    });
    await screen.findByRole("option", { name: /gpt-new/ });
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");

    fireEvent.click(trigger);
    expect(screen.getByText("iaModelRefreshing")).toBeInTheDocument();
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");

    await act(async () => {
      second.resolve(successOutcome("openai", ["gpt-newer"]));
    });
    expect(await screen.findByRole("option", { name: /gpt-newer/ })).toBeInTheDocument();
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");
  });

  it("times out a stalled group request and ignores a late success", async () => {
    vi.useFakeTimers();
    try {
      const response = pendingResponse<CheckOutcome>();
      const { check } = setupPicker({
        initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
        checkImpl: () => response.promise,
      });
      const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

      fireEvent.click(trigger);
      expect(check).toHaveBeenCalledTimes(1);
      await act(async () => {
        vi.advanceTimersByTime(5_000);
      });

      expect(screen.getByText("iaModelRefreshStaleRetry")).toBeInTheDocument();
      expect(screen.getByRole("option", { name: /gpt-old/ })).toBeInTheDocument();

      await act(async () => {
        response.resolve(successOutcome("openai", ["gpt-new"]));
        await Promise.resolve();
      });
      expect(screen.queryByRole("option", { name: /gpt-new/ })).not.toBeInTheDocument();
      expect(screen.getByText("iaModelRefreshStaleRetry")).toBeInTheDocument();
      expect(screen.getByRole("option", { name: /gpt-old/ })).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("marks the current model unavailable when its provider is no longer configured", () => {
    setupPicker({
      initialCatalog: makeCatalog({ id: "zhipu", display_name: "Zhipu", models: ["glm-old"] }),
      configuration: { model_provider_id: "openai", model_id: "gpt-old" },
      checkImpl: async () => successOutcome("zhipu", ["glm-old"]),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");
  });

  it("prefers the authoritative check result over a stale saved provider", async () => {
    const initial = makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] });
    const refreshed = makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-new"] });
    const staleProvider = providerFrom(initial, "openai");
    const freshProvider = providerFrom(refreshed, "openai");
    setupPicker({
      initialCatalog: initial,
      checkImpl: async () => ({
        check: { id: "openai", status: "connected", models: ["gpt-new"], provider: freshProvider },
        savedProvider: staleProvider,
        catalog: refreshed,
      }),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);

    expect(await screen.findByRole("option", { name: /gpt-new/ })).toBeInTheDocument();
    expect(trigger).toHaveTextContent("iaModelUnavailableTag");
  });

  it("marks the current model unavailable before a delayed catalog refetch replaces stale data", async () => {
    const initial = makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] });
    const refreshed = makeCatalog({
      id: "openai",
      display_name: "OpenAI",
      models: ["gpt-new"],
      last_checked_at: "2026-12-24T11:00:00Z",
    });
    setupPicker({
      initialCatalog: initial,
      checkImpl: async () => ({
        check: {
          id: "openai",
          status: "connected",
          models: ["gpt-new"],
          last_checked_at: "2026-12-24T11:00:00Z",
          provider: providerFrom(refreshed, "openai"),
        },
        savedProvider: providerFrom(initial, "openai"),
      }),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);

    await waitFor(() => expect(trigger).toHaveTextContent("iaModelUnavailableTag"));
    expect(screen.getByText("iaModelUnavailable")).toBeInTheDocument();
  });

  it("clears the unavailable marker when a newer catalog update contains the model again", async () => {
    const initial = makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] });
    const refreshed = makeCatalog({
      id: "openai",
      display_name: "OpenAI",
      models: ["gpt-new"],
      last_checked_at: "2026-12-24T11:00:00Z",
    });
    const { setCatalog } = setupPicker({
      initialCatalog: initial,
      checkImpl: async () => ({
        check: {
          id: "openai",
          status: "connected",
          models: ["gpt-new"],
          last_checked_at: "2026-12-24T11:00:00Z",
          provider: providerFrom(refreshed, "openai"),
        },
        savedProvider: providerFrom(initial, "openai"),
      }),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);
    await waitFor(() => expect(trigger).toHaveTextContent("iaModelUnavailableTag"));

    setCatalog(
      makeCatalog({
        id: "openai",
        display_name: "OpenAI",
        models: ["gpt-old"],
        last_checked_at: "2026-12-24T11:05:00Z",
      }),
    );

    expect(trigger).not.toHaveTextContent("iaModelUnavailableTag");
    expect(screen.queryByText("iaModelUnavailable")).not.toBeInTheDocument();
  });

  it("aborts the in-flight group check when the picker unmounts", () => {
    const pending = pendingResponse<CheckOutcome>();
    const signals: Array<AbortSignal | undefined> = [];
    const { unmount } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: (_providerID, signal) => {
        signals.push(signal);
        return pending.promise;
      },
    });

    fireEvent.click(screen.getByRole("combobox", { name: "iaModelTitle" }));
    expect(signals[0]?.aborted).toBe(false);

    unmount();
    expect(signals[0]?.aborted).toBe(true);
  });

  it("single-flights a retry while the group check is already in flight", async () => {
    const first = pendingResponse<CheckOutcome>();
    const retry = pendingResponse<CheckOutcome>();
    let calls = 0;
    const { check } = setupPicker({
      initialCatalog: makeCatalog({ id: "openai", display_name: "OpenAI", models: ["gpt-old"] }),
      checkImpl: () => (++calls === 1 ? first.promise : retry.promise),
    });

    fireEvent.click(screen.getByRole("combobox", { name: "iaModelTitle" }));
    await act(async () => {
      first.reject(new Error("network down"));
    });

    const retryOption = (await screen.findByText("iaModelRefreshStaleRetry")).closest('[role="option"]');
    expect(retryOption).not.toBeNull();
    fireEvent.click(retryOption!);
    expect(check).toHaveBeenCalledTimes(2);

    const loadingOption = screen.getByText("iaModelRefreshing").closest('[role="option"]');
    expect(loadingOption).not.toBeNull();
    fireEvent.click(loadingOption!);
    expect(check).toHaveBeenCalledTimes(2);

    await act(async () => {
      retry.resolve(successOutcome("openai", ["gpt-new"]));
    });
    expect(await screen.findByRole("option", { name: /gpt-new/ })).toBeInTheDocument();
  });

  it("moves keyboard focus into an unrequested group and refreshes it when visible", async () => {
    const observers = stubIntersectionObserver();
    const initial = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-old"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-old"] },
    );
    const afterOpenAI = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-old"] },
    );
    const afterZhipu = makeCatalog(
      { id: "openai", display_name: "OpenAI", models: ["gpt-new"] },
      { id: "zhipu", display_name: "Zhipu", models: ["glm-new"] },
    );
    const { check } = setupPicker({
      initialCatalog: initial,
      checkImpl: async (providerID) =>
        providerID === "openai"
          ? successOutcome("openai", ["gpt-new"], afterOpenAI)
          : successOutcome("zhipu", ["glm-new"], afterZhipu),
    });

    fireEvent.click(screen.getByRole("combobox", { name: "iaModelTitle" }));
    await act(async () => {});
    expect(check).toHaveBeenCalledTimes(1);

    const search = screen.getByRole("combobox", { name: "iaModelSearch" });
    fireEvent.keyDown(search, { key: "ArrowDown" });
    const activeId = search.getAttribute("aria-activedescendant");
    expect(activeId).toBeTruthy();
    const activeOption = document.getElementById(activeId!);
    expect(activeOption?.closest("[data-combobox-group-key]")).toHaveAttribute("data-combobox-group-key", "zhipu");

    const observer = observers.at(-1);
    const zhipuGroup = observer?.targets.find((node) => node.dataset.comboboxGroupKey === "zhipu");
    expect(zhipuGroup).toBeDefined();
    await act(async () => {
      observer!.callback(
        [{ isIntersecting: true, target: zhipuGroup! } as unknown as IntersectionObserverEntry],
        {} as IntersectionObserver,
      );
    });
    await act(async () => {});

    expect(check).toHaveBeenLastCalledWith(
      "zhipu",
      { connect: false, preserve_on_failure: true, discovery_only: true },
      { signal: expect.any(AbortSignal) },
    );
    expect(await screen.findByRole("option", { name: /glm-new/ })).toBeInTheDocument();
  });

  it("selects the normalized provider alias option", async () => {
    setupPicker({
      initialCatalog: makeCatalog({ id: "csghub_lite", display_name: "Lite", models: ["glm-old"] }),
      configuration: { model_provider_id: "csghub_lite", model_id: "glm-old" },
      checkImpl: async () => successOutcome("csghub-lite", ["glm-old"]),
    });
    const trigger = screen.getByRole("combobox", { name: "iaModelTitle" });

    fireEvent.click(trigger);

    const option = await screen.findByRole("option", { name: /glm-old/ });
    expect(option).toHaveAttribute("aria-selected", "true");
  });
});
