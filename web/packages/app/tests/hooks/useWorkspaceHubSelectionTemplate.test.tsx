import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fetchHubTemplate, fetchHubWorkspace, fetchHubWorkspaceFile } from "@/api/hub";
import { useWorkspaceHubSelection } from "@/hooks/workspace/useWorkspaceHubSelection";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import { useWorkspaceUiStore } from "@/hooks/workspace/workspaceUiStore";
import type { HubTemplate } from "@/models/hubWorkspace";
import { paneFromLocation } from "@/models/routing";
import { openCSGAuthGuardStub } from "../helpers/openCSGAuthGuard";

vi.mock("@/api/hub", async () => ({
  ...(await vi.importActual<typeof import("@/api/hub")>("@/api/hub")),
  fetchHubTemplate: vi.fn(),
  fetchHubWorkspace: vi.fn(),
  fetchHubWorkspaceFile: vi.fn(),
  updateHubWorkspaceFile: vi.fn(),
}));

const t = (key: string) => key;
const auth = openCSGAuthGuardStub(false);

const template: HubTemplate = {
  id: "template-1",
  name: "template-one",
  display_name: "Template One",
  runtime_kind: "codex",
  source: { kind: "local", name: "local" },
  uid: "uid-template-1",
  revision: 1,
  updated_at: "2026-12-10T00:00:00Z",
};

const templateID = "template-1";

function setup(
  selectedTemplateID: string,
  templates: HubTemplate[],
  loaded = true,
  templatesQuery?: { isLoading?: boolean; isFetching?: boolean },
  activePane = paneFromLocation(`/templates/${selectedTemplateID}`),
  selectedPath = "instructions/AGENTS.md",
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } }),
) {
  useWorkspaceUiStore.setState({
    selectedHubResourceType: "template",
    selectedHubTemplateId: selectedTemplateID,
    selectedHubWorkspacePath: selectedPath,
    selectedHubSkillName: "",
    selectedHubSkillPath: "",
    selectedMCPServerName: "",
    selectedKnowledgeBaseID: "",
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  const hook = renderHook(
    () =>
      useWorkspaceHubSelection({
        activePane,
        templates,
        templatesQuery: templatesQuery as never,
        loaded,
        openCSGAuthGuard: auth,
        t,
      }),
    { wrapper },
  );
  return { ...hook, client };
}

beforeEach(() => {
  vi.mocked(fetchHubTemplate).mockReset();
  vi.mocked(fetchHubWorkspace).mockReset();
  vi.mocked(fetchHubWorkspaceFile).mockReset();
  // The detail endpoint can report a newer revision than the list snapshot.
  // Reading it used to reset the workspace key and re-read the selected file.
  vi.mocked(fetchHubTemplate).mockResolvedValue({
    ...template,
    revision: 2,
    updated_at: "2026-12-10T00:05:00Z",
  });
  vi.mocked(fetchHubWorkspace).mockResolvedValue({ kind: "dir", entries: [] });
  vi.mocked(fetchHubWorkspaceFile).mockResolvedValue({
    path: "instructions/AGENTS.md",
    content: "# Instructions",
  });
});

describe("template detail loading", () => {
  it("shows the republished V1 roster when the remote catalog still lists V2", async () => {
    const member = { id: "lead", path: "agents/lead", name: "Editor" };
    const team = { title: "Team", lead_member_id: member.id, members: [member] };
    const catalog = {
      ...template,
      template_type: "team",
      source: { kind: "remote" },
      team,
      revision: 2,
      updated_at: "2026-12-10T00:00:00.123456788Z",
    };
    const writer = { ...member, name: "Writer", agent: { description: "Restored profile" } };
    vi.mocked(fetchHubTemplate).mockResolvedValue({
      ...catalog,
      revision: 1,
      updated_at: "2026-12-10T00:00:00.123456789Z",
      team: { ...team, members: [writer] },
    });
    const { result, unmount, client } = setup(templateID, [catalog]);
    await waitFor(() => expect(result.current.selectedHubTemplateView?.revision).toBe(1));
    expect(result.current.selectedHubTemplateView?.team?.members).toEqual([writer]);
    expect(fetchHubTemplate).toHaveBeenCalledExactlyOnceWith(templateID);
    unmount();
    // Reopen while the previous detail is still fresh in the shared cache.
    const reopened = setup(templateID, [catalog], true, undefined, undefined, "", client);
    await waitFor(() => expect(reopened.result.current.selectedHubTemplateView?.revision).toBe(1));
    expect(reopened.result.current.selectedHubTemplateView?.team?.members).toEqual([writer]);
    expect(fetchHubTemplate).toHaveBeenCalledTimes(2);
    reopened.unmount();
    client.clear();
  });

  it("reads the selected template from the list without a second detail request", async () => {
    const { result, unmount, client } = setup(templateID, [template]);

    await waitFor(() => expect(fetchHubWorkspace).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(fetchHubWorkspaceFile).toHaveBeenCalledTimes(1));
    expect(fetchHubTemplate).not.toHaveBeenCalled();
    expect(result.current.selectedHubTemplateView?.id).toBe(template.id);
    await waitFor(() => expect(result.current.workspaceTreeLoading).toBe(false));

    // The list revision must stay the workspace key. If the newer detail
    // revision replaced it, the selected file would be read a second time.
    expect(fetchHubWorkspaceFile).toHaveBeenCalledWith(template.id, "instructions/AGENTS.md");
    let versionKey = "";
    await waitFor(() => {
      const fileKeys = client
        .getQueryCache()
        .findAll({ queryKey: workspaceQueryKeys.hubWorkspaceFile(template.id, "instructions/AGENTS.md") });
      expect(fileKeys).toHaveLength(1);
      expect(client.getQueryData<{ content?: string }>(fileKeys[0].queryKey)?.content).toBe("# Instructions");
      versionKey = String(fileKeys[0].queryKey.at(-1));
    });
    expect(versionKey).toContain(",1,");
    expect(versionKey).not.toContain(",2,");

    unmount();
    client.clear();
  });

  it("does not retry a preloaded file that is missing from the template", async () => {
    vi.mocked(fetchHubWorkspaceFile).mockRejectedValue({ status: 404, message: "not found" });
    const { unmount, client } = setup(templateID, [template]);

    await waitFor(() => expect(fetchHubWorkspaceFile).toHaveBeenCalled());
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30));
    });
    const settledCalls = vi.mocked(fetchHubWorkspaceFile).mock.calls.length;
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30));
    });
    expect(fetchHubWorkspaceFile).toHaveBeenCalledTimes(settledCalls);

    unmount();
    client.clear();
  });

  it("retries a transient preload failure without caching it as missing", async () => {
    vi.mocked(fetchHubWorkspaceFile)
      .mockRejectedValueOnce({ status: 503, message: "temporarily unavailable" })
      .mockResolvedValue({ path: "instructions/AGENTS.md", content: "# Instructions" });
    const { result, unmount, client } = setup(templateID, [template], true, undefined, undefined, "");

    await waitFor(() => expect(fetchHubWorkspaceFile).toHaveBeenCalledTimes(2));
    await waitFor(() =>
      expect(result.current.detailPaneProps.workspaceFiles["instructions/AGENTS.md"]?.content).toBe("# Instructions"),
    );

    unmount();
    client.clear();
  });

  it("fetches a template directly when the route points outside the loaded list", async () => {
    vi.mocked(fetchHubTemplate).mockResolvedValue({ ...template, id: "template-2" });
    const { result, unmount, client } = setup("template-2", []);

    await waitFor(() => expect(fetchHubTemplate).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(result.current.selectedHubTemplateView?.id).toBe("template-2"));

    unmount();
    client.clear();
  });

  it("fetches detail for a direct route while the list is still loading", async () => {
    vi.mocked(fetchHubTemplate).mockResolvedValue({ ...template, id: "template-2" });
    const { unmount, client } = setup("template-2", [], true, { isLoading: true });

    await waitFor(() => expect(fetchHubTemplate).toHaveBeenCalledTimes(1));

    unmount();
    client.clear();
  });

  it("waits for the list to settle before fetching a stored selection outside the route", async () => {
    const queryState = { isLoading: false, isFetching: true };
    const { rerender, unmount, client } = setup(templateID, [], true, queryState, paneFromLocation("/agents"));

    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(fetchHubTemplate).not.toHaveBeenCalled();

    act(() => {
      queryState.isFetching = false;
      rerender();
    });
    await waitFor(() => expect(fetchHubTemplate).toHaveBeenCalledTimes(1));

    unmount();
    client.clear();
  });

  it("fetches detail when the list entry has no revision metadata", async () => {
    const partial = { ...template, revision: 0 };
    const { result, unmount, client } = setup(templateID, [partial]);

    await waitFor(() => expect(fetchHubTemplate).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(result.current.selectedHubTemplateView?.revision).toBe(2));

    unmount();
    client.clear();
  });

  it("keeps the newer list revision over a stale cached detail", async () => {
    const listTemplate = { ...template, revision: 2, updated_at: "2026-12-10T00:05:00Z" };
    const { result, client, unmount } = setup(templateID, [listTemplate]);
    act(() => {
      client.setQueryData(workspaceQueryKeys.hubTemplate(templateID), {
        ...template,
        revision: 1,
        updated_at: "2026-12-10T00:00:00Z",
      });
    });

    await waitFor(() => expect(result.current.selectedHubTemplateView?.revision).toBe(2));

    unmount();
    client.clear();
  });

  it("lets a later list row win after another window rolls the revision back", async () => {
    const initialRow = { ...template, revision: 0 };
    // Both timestamps fall in the same millisecond; only the nanosecond
    // fraction distinguishes the rollback from the stale cached detail.
    const listRow = { ...template, revision: 1, updated_at: "2026-12-10T00:10:00.123456789Z" };
    vi.mocked(fetchHubTemplate).mockResolvedValue({
      ...template,
      revision: 2,
      updated_at: "2026-12-10T00:10:00.123456788Z",
    });
    useWorkspaceUiStore.setState({
      selectedHubResourceType: "template",
      selectedHubTemplateId: templateID,
      selectedHubWorkspacePath: "instructions/AGENTS.md",
      selectedHubSkillName: "",
      selectedHubSkillPath: "",
      selectedMCPServerName: "",
      selectedKnowledgeBaseID: "",
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result, rerender, unmount } = renderHook(
      ({ rows }: { rows: HubTemplate[] }) =>
        useWorkspaceHubSelection({
          activePane: paneFromLocation(`/templates/${templateID}`),
          templates: rows,
          templatesQuery: { isLoading: false, isFetching: false } as never,
          loaded: true,
          openCSGAuthGuard: auth,
          t,
        }),
      { wrapper, initialProps: { rows: [initialRow] } },
    );

    await waitFor(() => expect(result.current.hubTemplateDetail?.revision).toBe(2));
    act(() => rerender({ rows: [listRow] }));

    await waitFor(() => expect(result.current.selectedHubTemplateView?.revision).toBe(1));

    unmount();
    client.clear();
  });

  it("parses updated_at instead of comparing timestamp strings", async () => {
    const listTemplate = {
      ...template,
      revision: 2,
      display_name: "List Name",
      updated_at: "2026-12-10T00:05:00Z",
    };
    const { result, client, unmount } = setup(templateID, [listTemplate]);
    act(() => {
      client.setQueryData(workspaceQueryKeys.hubTemplate(templateID), {
        ...template,
        revision: 2,
        display_name: "Detail Name",
        updated_at: "2026-12-10T00:05:00.500Z",
      });
    });

    await waitFor(() => expect(result.current.selectedHubTemplateView?.display_name).toBe("Detail Name"));

    unmount();
    client.clear();
  });

  it("keeps detail for a partial list row even when the row writes later", async () => {
    const partial = {
      ...template,
      revision: 0,
      display_name: "List Name",
      updated_at: "2026-12-10T00:10:00Z",
    };
    vi.mocked(fetchHubTemplate).mockResolvedValue({
      ...template,
      revision: 0,
      display_name: "Detail Name",
      updated_at: "2026-12-10T00:00:00Z",
    });
    const { result, unmount, client } = setup(templateID, [partial]);

    await waitFor(() => expect(result.current.selectedHubTemplateView?.display_name).toBe("Detail Name"));

    unmount();
    client.clear();
  });
});
