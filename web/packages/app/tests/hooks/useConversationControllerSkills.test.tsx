import { clearTestComposerDrafts } from "../helpers/composerDrafts";
import { createQueryWrapper } from "../helpers/queryClient";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import { useState } from "react";
import { act, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { fetchConversationResourceBatch } from "@/api/agentResources";
import type { AgentSkillSummary } from "@/api/agents";
const batch = (items: AgentSkillSummary[]) => ({
  items: items.map((item) => ({
    ...item,
    source: "skill" as const,
    id: item.name,
    type: "skill" as const,
    available: item.enabled !== false,
    enabled: item.enabled !== false,
  })),
  page: 1,
  per: 20,
  total: items.length,
  list_revision: "test",
  has_more: false,
});
import { useConversationController } from "@/hooks/workspace/useConversationController";
import type { AgentLike } from "@/models/agents";
import type { IMConversation, IMData, IMUser, TranslateFn } from "@/models/conversations";
import { WorkspacePaneTypes } from "@/models/routing";
import { FloatingChat } from "@/pages/WorkspacePage/components/FloatingChat";
import { openCSGAuthGuardStub } from "../helpers/openCSGAuthGuard";

afterEach(clearTestComposerDrafts);

vi.mock("@/api/agentResources", () => ({ fetchConversationResourceBatch: vi.fn() }));

vi.mock("@/shared/realtime/imEvents", () => ({
  subscribeIMEvents: () => () => {},
}));

const commandLabels: Record<string, string> = { slashCreateAgent: "创建智能体", slashCreateRoom: "创建房间" };
const t: TranslateFn = (key) => commandLabels[key] ?? key;

const users: IMUser[] = [
  { id: "u-admin", name: "admin", role: "admin", avatar: "AD", accent_hex: "#dc2626" },
  {
    id: "u-skill-worker",
    name: "skill-worker",
    role: "worker",
    avatar: "SW",
    accent_hex: "#2563eb",
  },
];

const directConversation: IMConversation = {
  id: "room-skill",
  is_direct: true,
  members: ["u-admin", "u-skill-worker"],
  messages: [],
  title: "skill-worker",
};

type SkillHarnessFixture = {
  agent: AgentLike;
  conversation: IMConversation;
  users: IMUser[];
};

const defaultFixture: SkillHarnessFixture = {
  agent: {
    id: "u-skill-worker",
    name: "skill-worker",
    role: "worker",
    avatar: "SW",
    runtime_kind: "codex",
    status: "running",
  },
  conversation: directConversation,
  users,
};

const floatingFixture: SkillHarnessFixture = {
  agent: {
    id: "u-floating-skill-worker",
    name: "floating-skill-worker",
    role: "worker",
    avatar: "FS",
    runtime_kind: "codex",
    status: "running",
  },
  conversation: {
    id: "room-floating-skill",
    is_direct: true,
    members: ["u-admin", "u-floating-skill-worker"],
    messages: [],
    title: "floating-skill-worker",
  },
  users: [
    users[0],
    {
      id: "u-floating-skill-worker",
      name: "floating-skill-worker",
      role: "worker",
      avatar: "FS",
      accent_hex: "#2563eb",
    },
  ],
};

function useConversationControllerHarness(fixture: SkillHarnessFixture = defaultFixture) {
  const [data] = useState<IMData>({
    current_user_id: "u-admin",
    rooms: [fixture.conversation],
    users: fixture.users,
  });

  return useConversationController({
    activeConversationId: fixture.conversation.id,
    activePane: { type: WorkspacePaneTypes.conversation, id: fixture.conversation.id },
    agents: [fixture.agent],
    authBusyProvider: "",
    authStatuses: {},
    data,
    locale: "en",
    managerProfile: null,
    managerProfileIncomplete: false,
    hasObservedWorkLease: () => false,
    messageActionBusy: "",
    messageActionFeedback: { key: "", message: "" },
    navigatePane: vi.fn(),
    onMessageAction: vi.fn(),
    onProviderLogin: vi.fn(),
    openCSGAuthGuard: openCSGAuthGuardStub(),
    rooms: [fixture.conversation],
    selectComputer: vi.fn(),
    selectConversation: vi.fn(),
    setActiveConversationId: vi.fn(),
    setBootstrapData: vi.fn(),
    setShowToolCalls: vi.fn(),
    showToolCalls: false,
    t,
    theme: "light",
    workingParticipantsForRoom: () => [],
  });
}

describe("useConversationController skill loading", () => {
  beforeEach(() => {
    vi.mocked(fetchConversationResourceBatch).mockReset();
  });

  it("loads slash skills through the unified resource API", async () => {
    vi.mocked(fetchConversationResourceBatch).mockResolvedValue(
      batch([{ name: "reviewer", description: "Review pull requests", enabled: true }]),
    );
    const { result } = renderHook(() => useConversationControllerHarness(), { wrapper: createQueryWrapper().wrapper });
    const editor = document.createElement("div");
    editor.textContent = "/";
    document.body.append(editor);
    const range = document.createRange();
    range.setStart(editor.firstChild || editor, 1);
    range.collapse(true);
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);

    expect(fetchConversationResourceBatch).not.toHaveBeenCalled();
    await act(async () => {
      (result.current.conversationViewProps.editorRef as { current: HTMLDivElement | null }).current = editor;
      result.current.conversationViewProps.onSyncComposer();
    });

    await waitFor(() =>
      expect(result.current.conversationViewProps.slashCandidates).toContainEqual({
        name: "reviewer",
        description: "Review pull requests",
        type: "skill",
      }),
    );

    expect(result.current.conversationViewProps.slashCandidates.some((item) => item.name === "disabled")).toBe(false);
    act(() => {
      result.current.conversationViewProps.onApplySlashCandidate("reviewer");
    });

    expect(editor.querySelector("[data-composer-resource]")).toHaveTextContent("reviewer");
    expect(result.current.conversationViewProps.draftSegments).toEqual([
      {
        type: "resource",
        text: "reviewer",
        agentID: "u-skill-worker",
        resource: { source: "skill", id: "reviewer", type: "skill", name: "reviewer" },
      },
      { type: "text", text: " " },
    ]);
    editor.remove();
  });

  it("refreshes added skills in floating chat and navigates them with Ctrl+N and Ctrl+P", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchConversationResourceBatch)
      .mockResolvedValueOnce(batch([]))
      .mockResolvedValue(
        batch([
          { name: "alpha", description: "Alpha skill", enabled: true },
          { name: "beta", description: "Beta skill", enabled: true },
        ]),
      );
    const query = createQueryWrapper();
    function Harness() {
      const controller = useConversationControllerHarness(floatingFixture);
      return (
        <FloatingChat
          avatarFallback="FS"
          chatProps={{
            ...controller.conversationViewProps,
            conversation: floatingFixture.conversation,
            onPreviewUser: () => {},
          }}
          locale="en"
          open={true}
          t={t}
          title="floating-skill-worker"
          onOpenChange={() => {}}
        />
      );
    }

    render(<Harness />, { wrapper: query.wrapper });
    expect(fetchConversationResourceBatch).not.toHaveBeenCalled();
    const editor = screen.getByLabelText("floatingChatInputPlaceholder");
    await user.click(editor);
    await user.type(editor, "/");
    await waitFor(() => expect(fetchConversationResourceBatch).toHaveBeenCalledTimes(1));
    await act(async () => {
      await query.client.invalidateQueries({ queryKey: workspaceQueryKeys.agentSkills(floatingFixture.agent.id!) });
    });

    await waitFor(() => expect(fetchConversationResourceBatch).toHaveBeenCalledTimes(2));
    const picker = screen.getByRole("listbox");
    const alpha = within(picker).getByRole("option", { name: /alpha/i });
    const beta = within(picker).getByRole("option", { name: /beta/i });
    expect(within(picker).queryByRole("option", { name: /new/i })).not.toBeInTheDocument();
    expect(within(picker).getByRole("option", { name: /创建智能体/ })).toHaveAttribute("aria-selected", "true");
    expect(alpha).toHaveAttribute("aria-selected", "false");
    expect(beta).toHaveAttribute("aria-selected", "false");

    await user.keyboard("{Control>}p{/Control}");
    expect(beta).toHaveAttribute("aria-selected", "true");

    await user.keyboard("{Control>}p{/Control}");
    expect(alpha).toHaveAttribute("aria-selected", "true");

    await user.keyboard("{Control>}n{/Control}");
    expect(beta).toHaveAttribute("aria-selected", "true");

    await user.keyboard("{Control>}p{/Control}");
    expect(alpha).toHaveAttribute("aria-selected", "true");
  });

  it("opens the slash picker at the caret before existing draft text", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchConversationResourceBatch).mockResolvedValue(batch([]));

    const managerFixture: SkillHarnessFixture = {
      ...floatingFixture,
      agent: { ...floatingFixture.agent, role: "manager" },
      users: floatingFixture.users.map((user) =>
        user.id === floatingFixture.agent.id ? { ...user, role: "manager" } : user,
      ),
    };

    function Harness() {
      const controller = useConversationControllerHarness(managerFixture);
      return (
        <FloatingChat
          avatarFallback="FS"
          chatProps={{
            ...controller.conversationViewProps,
            conversation: floatingFixture.conversation,
            onPreviewUser: () => {},
          }}
          locale="en"
          open={true}
          t={t}
          title="floating-skill-worker"
          onOpenChange={() => {}}
        />
      );
    }

    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    const editor = screen.getByLabelText("floatingChatInputPlaceholder");
    await user.type(editor, "existing prompt");

    const existingText = editor.firstChild;
    expect(existingText?.nodeType).toBe(Node.TEXT_NODE);
    editor.focus();
    const range = document.createRange();
    range.setStart(existingText || editor, 0);
    range.collapse(true);
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);
    await user.keyboard("/");

    const picker = await screen.findByRole("listbox");
    expect(within(picker).queryByRole("option", { name: /new/i })).not.toBeInTheDocument();
    const createRoom = within(picker).getByRole("option", { name: /创建房间/ });
    expect(editor).toHaveTextContent("/existing prompt");

    await user.click(createRoom);
    expect(editor.querySelector('[data-composer-slash-token="true"]')).toHaveTextContent("/创建房间");
    expect(editor).toHaveTextContent("/创建房间 existing prompt");
  });
});
