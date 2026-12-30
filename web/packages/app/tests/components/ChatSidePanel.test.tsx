import { ScionContext } from "@/components/business/ScionContext";
import * as scion from "@/api/scionRooms";
import { subscribeSidebarAutoCollapse } from "@/shared/layout/sidebarAutoCollapse";
import testChatSidePanelStyles from "@/components/business/ChatSidePanel/ChatSidePanel.module.css";
import { useEffect, useRef } from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useFileMentions } from "@/components/business/ConversationPane/FileMentionPicker/useFileMentions";
import { ChatSidePanel, useChatTools } from "@/components/business/ChatSidePanel";
import { fetchMessagePageRequest } from "@/api/im";
import { chatSidePanelKey } from "@/components/business/ChatSidePanel/useChatSidePanel";
import { initialChatSideState, openChatSideTab, serializeChatSideState } from "@/models/chatSidePanel";
import * as platform from "@/shared/platform/desktopBridge";
import { createTranslator } from "@/shared/i18n";
import { parseComposerSegments } from "@/models/composer";
import {
  fetchRoomFileMessages,
  fetchRoomFiles,
  fetchWorkspaceDirectory,
  fetchFileLocation,
  openFileLocation,
} from "@/api/chatFiles";
import type { IMConversation } from "@/models/conversations";
import { createQueryWrapper } from "../helpers/queryClient";
import { fetchBrowserSessions, closeBrowserSession, openUserBrowser, type BrowserSession } from "@/api/browser";

vi.mock("@/api/im", async (original) => ({
  ...(await original<typeof import("@/api/im")>()),
  fetchMessagePageRequest: vi.fn(),
}));

vi.mock("@/api/browser", async (original) => ({
  ...(await original<typeof import("@/api/browser")>()),
  fetchBrowserSessions: vi.fn().mockResolvedValue([]),
  openUserBrowser: vi.fn(),
  releaseBrowserControl: vi.fn().mockResolvedValue(undefined),
  closeBrowserSession: vi.fn().mockResolvedValue(undefined),
  fetchBrowserFrame: vi.fn(() => new Promise(() => {})),
}));

vi.mock("@/api/chatFiles", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/chatFiles")>()),
  fetchRoomFiles: vi.fn(),
  fetchRoomFileMessages: vi.fn(),
  fetchWorkspaceDirectory: vi.fn(),
  fetchFileLocation: vi.fn(),
  openFileLocation: vi.fn(),
}));
vi.mock("@/shared/realtime/imEvents", () => ({ subscribeIMEvents: vi.fn(() => () => {}) }));
import { WorkspaceControllerProvider, type WorkspaceController } from "@/hooks/workspace";
import { getPersonalDrive } from "@/api/driveWorkspace";
import { emptyAuthStatus } from "@/models/auth";
vi.mock("@/api/driveWorkspace");

const t = createTranslator("en");
const agents = [{ id: "alice", name: "Alice", role: "worker" }];
const usersById = new Map();
const conversation: IMConversation = {
  id: "sidebar-test",
  title: "Alice",
  is_direct: true,
  members: ["admin", "alice"],
  messages: [],
};

function Harness({
  room = conversation,
  availableAgents = agents,
  previousOutput = false,
  initialThread = false,
  hasRoomTasks = false,
  onThreadClose = () => {},
}: {
  room?: IMConversation;
  availableAgents?: typeof agents;
  previousOutput?: boolean;
  initialThread?: boolean;
  hasRoomTasks?: boolean;
  onThreadClose?: () => void;
}) {
  const editorRef = useRef<HTMLDivElement>(null);
  const tools = useChatTools({
    conversation: room,
    currentUserID: "admin",
    agents: availableAgents,
    usersById,
    editorRef,
    hasRoomTasks,
    t,
  });
  const { openTab } = tools.controller;
  const openedThread = useRef(false);
  useEffect(() => {
    if (initialThread && !openedThread.current) {
      openedThread.current = true;
      openTab({ id: "thread", kind: "thread", rootID: "thread-root" });
    }
  }, [initialThread, openTab]);
  return (
    <main className="chat-panel">
      <header className="chat-header">{tools.toolbar}</header>
      <div className="messages">
        {previousOutput && (
          <div data-message-id="prior" data-file-agent-id="alice">
            <div className="message-content">
              <a href="./previous.md">Earlier output</a>
            </div>
          </div>
        )}
      </div>
      <footer className="composer">
        <div ref={editorRef} role="textbox" contentEditable suppressContentEditableWarning />
      </footer>
      <ChatSidePanel
        controller={tools.controller}
        fileScope={tools.fileScope}
        conversation={room}
        agents={agents}
        usersById={usersById}
        locale="en"
        t={t}
        onReference={tools.onReference}
        onPreview={(item) => tools.openPreview({ items: [item], index: 0 }, "files")}
        onSources={tools.openSources}
        onCollapse={tools.collapse}
        onThreadSelect={() => {}}
        onThreadClose={onThreadClose}
        roomTasksPanel={hasRoomTasks ? <div>Current room task board</div> : undefined}
      />
    </main>
  );
}

function MentionHarness({ directFiles = false } = {}) {
  const editorRef = useRef<HTMLDivElement>(null);
  const mentions = useFileMentions({
    scope: { directFiles, roomID: "directory-mention-test", userID: "admin", agents, defaultAgentID: "alice" },
    editorRef,
    onSync: () => {},
    people: [],
    onPerson: () => {},
    t,
  });
  return (
    <>
      <div
        ref={editorRef}
        role="textbox"
        contentEditable
        suppressContentEditableWarning
        onInput={mentions.sync}
        onKeyDown={mentions.handleKeyDown}
      />
      {mentions.picker}
    </>
  );
}

function mockManualBrowser() {
  vi.mocked(openUserBrowser)
    .mockClear()
    .mockImplementationOnce(async (roomID, url) => {
      const session: BrowserSession = {
        id: "manual-browser",
        room_id: roomID,
        url,
        title: "Example",
        host: "server",
        revision: 1,
        width: 1280,
        height: 800,
        can_go_back: false,
        can_go_forward: false,
        user_controlled: true,
      };
      vi.mocked(fetchBrowserSessions).mockResolvedValue([session]);
      return { session, token: "manual-browser-capability" };
    });
}

describe("shared chat sidebar", () => {
  it("opens room tasks as a singleton tab and restores it after other tools", async () => {
    const user = userEvent.setup();
    render(<Harness room={{ ...conversation, id: "room-task-panel", is_direct: false }} hasRoomTasks />, {
      wrapper: createQueryWrapper().wrapper,
    });
    await user.click(screen.getByRole("button", { name: "Room tasks" }));
    expect(screen.getByRole("tabpanel", { name: "Room tasks" })).toHaveTextContent("Current room task board");
    await user.click(screen.getByRole("button", { name: "Browser" }));
    await user.click(screen.getByRole("button", { name: "Room tasks" }));
    expect(screen.getAllByRole("tab", { name: "Room tasks" })).toHaveLength(1);
    expect(screen.getByRole("tab", { name: "Room tasks" })).toHaveAttribute("aria-selected", "true");
    await user.click(screen.getByRole("button", { name: "Close tab Room tasks" }));
    expect(screen.queryByRole("tab", { name: "Room tasks" })).not.toBeInTheDocument();
  });

  it("keeps room tasks unavailable for chats without a room task panel", () => {
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    expect(screen.queryByRole("button", { name: "Room tasks" })).not.toBeInTheDocument();
  });

  it("hides Agent selection in a direct chat, displays the workspace breadcrumb and opens its path through the menu", async () => {
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    expect(
      within(await screen.findByRole("navigation", { name: "Workspace files" })).getByText("Alice"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Workspace agent" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Open file or directory" }));
    await user.click(screen.getByRole("menuitem", { name: "Open in file manager" }));
    await waitFor(() =>
      expect(openFileLocation).toHaveBeenCalledWith(
        "sidebar-test",
        expect.objectContaining({ source: "workspace", agent_id: "alice", path: "" }),
        "system",
        "",
        "",
      ),
    );
    await user.click(screen.getByRole("button", { name: /^README.md/ }));
    await user.click(screen.getByRole("button", { name: "Open file or directory" }));
    await user.click(await screen.findByRole("menuitem", { name: "Open in VS Code" }));
    await waitFor(() =>
      expect(openFileLocation).toHaveBeenCalledWith(
        "sidebar-test",
        expect.objectContaining({ source: "workspace", agent_id: "alice", path: "README.md" }),
        "app:/Applications/Code.app",
        "",
        "",
      ),
    );
  });

  it("uses the workspace root name as the first breadcrumb and returns to it from a directory", async () => {
    const user = userEvent.setup();
    let releaseNested = () => {};
    const nestedGate = new Promise<void>((resolve) => {
      releaseNested = resolve;
    });
    vi.mocked(fetchWorkspaceDirectory).mockImplementation(async (_agent, path) => {
      if (path) await nestedGate;
      return {
        absolute_path: `/workspace/Alice${path ? `/${path}` : ""}`,
        open_targets: [],
        entries: path
          ? [{ path: "docs/guide.md", name: "guide.md", type: "file" }]
          : [{ path: "docs", name: "docs", type: "dir" }],
      };
    });
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    const breadcrumb = await screen.findByRole("navigation", { name: "Workspace files" });
    expect(within(breadcrumb).getByText("Alice")).toHaveAttribute("aria-current", "page");
    expect(breadcrumb.querySelector("img")).not.toBeInTheDocument();

    await user.click(await screen.findByRole("button", { name: "docs" }));
    expect(within(breadcrumb).getByRole("button", { name: "Alice" })).toBeInTheDocument();
    expect(within(breadcrumb).getByText("docs")).toHaveAttribute("aria-current", "page");
    releaseNested();
    await screen.findByRole("button", { name: /^guide.md/ });
    await user.click(within(breadcrumb).getByRole("button", { name: "Alice" }));
    expect(within(breadcrumb).getByText("Alice")).toHaveAttribute("aria-current", "page");
  });

  it("keeps Agent selection available in a room", async () => {
    const user = userEvent.setup();
    render(<Harness room={{ ...conversation, is_direct: false }} />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    expect(await screen.findByRole("combobox", { name: "Workspace agent" })).toBeInTheDocument();
  });

  it("defaults a room to its Manager workspace even when workers appear first", async () => {
    const user = userEvent.setup();
    render(
      <Harness
        room={{
          ...conversation,
          id: "room-manager-default",
          is_direct: false,
          members: ["admin", "alice", "agent-manager"],
        }}
        availableAgents={[...agents, { id: "agent-manager", name: "Manager", role: "manager" }]}
      />,
      { wrapper: createQueryWrapper().wrapper },
    );
    await user.click(screen.getByRole("button", { name: "Files" }));
    expect(await screen.findByRole("combobox", { name: "Workspace agent" })).toHaveTextContent("Manager");
  });

  it("references a directory while preserving the existing draft", async () => {
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    const editor = screen.getByRole("textbox");
    editor.textContent = "Existing draft ";
    editor.focus();
    const range = document.createRange();
    range.selectNodeContents(editor);
    range.collapse(false);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    document.dispatchEvent(new Event("selectionchange"));
    await user.click(screen.getByRole("button", { name: "Files" }));
    await user.click(await screen.findByRole("button", { name: "Reference file docs" }));
    await waitFor(() => expect(editor.textContent).toContain("Existing draft @docs/"));
    expect(parseComposerSegments(editor).filter((segment) => segment.type === "file")).toEqual([
      expect.objectContaining({
        reference: expect.objectContaining({ source: "workspace", agent_id: "alice", path: "docs" }),
      }),
    ]);
  });

  it("keeps a structured file mention on Enter without looking up room attachments", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      entries: [{ name: "test 合同.docx", path: "test 合同.docx", type: "file" }],
    });
    vi.mocked(fetchRoomFiles).mockClear();
    vi.mocked(fetchRoomFileMessages).mockClear();
    render(<MentionHarness directFiles />, { wrapper: createQueryWrapper().wrapper });
    const editor = screen.getByRole("textbox");
    await user.click(editor);
    await user.keyboard("@test");
    await screen.findByRole("option", { name: /test 合同.docx/ });
    await new Promise((resolve) => setTimeout(resolve, 200));
    expect(fetchRoomFiles).not.toHaveBeenCalled();
    expect(fetchRoomFileMessages).not.toHaveBeenCalled();
    await user.keyboard("{Enter}");
    expect(parseComposerSegments(editor)).toContainEqual(
      expect.objectContaining({
        type: "file",
        reference: expect.objectContaining({ source: "workspace", agent_id: "alice", path: "test 合同.docx" }),
      }),
    );
  });

  it("references directories with Enter, browses with Tab, and preserves IME composition", async () => {
    const user = userEvent.setup();
    render(<MentionHarness />, { wrapper: createQueryWrapper().wrapper });
    const editor = screen.getByRole("textbox");
    await user.click(editor);
    await user.keyboard("@docs");
    await screen.findByRole("option", { name: /@docs\// });
    fireEvent.keyDown(editor, { key: "Enter", isComposing: true });
    expect(editor.textContent).toBe("@docs");
    await user.keyboard("{Tab}");
    expect(editor.textContent).toBe("@docs/");
    editor.textContent = "";
    await user.click(editor);
    await user.keyboard("@docs");
    await screen.findByRole("option", { name: /@docs\// });
    await user.keyboard("{Enter}");
    expect(parseComposerSegments(editor).filter((segment) => segment.type === "file")).toEqual([
      expect.objectContaining({ reference: expect.objectContaining({ source: "workspace", path: "docs" }) }),
    ]);
  });

  it("opens a new tab from plus and lets the user choose a tool inside it", async () => {
    mockManualBrowser();
    const user = userEvent.setup();
    const wrapper = createQueryWrapper().wrapper;
    const view = render(<Harness />, { wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    const panel = screen.getByRole("complementary");
    await user.click(within(panel).getByRole("button", { name: "New tab" }));
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(within(panel).getByRole("tab", { name: "New tab" })).toHaveAttribute("aria-selected", "true");
    view.unmount();
    render(<Harness />, { wrapper });
    expect(screen.getByRole("tab", { name: "New tab" })).toHaveAttribute("aria-selected", "true");
    await user.click(screen.getByRole("button", { name: /^Browser.*Enter/ }));
    expect(screen.queryByRole("tab", { name: "New tab" })).not.toBeInTheDocument();
    expect(screen.getAllByRole("tab")).toHaveLength(2);
    const address = screen.getByRole("textbox", { name: "Web address" });
    await user.type(address, "example.org");
    expect(screen.getByRole("link", { name: "Open in system browser" })).toHaveAttribute(
      "href",
      "https://example.org/",
    );
    await user.keyboard("{Enter}");
    expect(openUserBrowser).toHaveBeenCalledExactlyOnceWith(conversation.id, "https://example.org/");
    const browser = within(await screen.findByRole("region", { name: "Agent browser" }));
    expect(browser.getByRole("textbox", { name: "Web address" })).toHaveValue("https://example.org/");
    expect(browser.getByRole("link", { name: "Open in system browser" })).toHaveAttribute(
      "href",
      "https://example.org/",
    );
    expect(screen.getByRole("tab", { name: "example.org" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getAllByRole("link")).toHaveLength(2);
  });

  it("places close all beside the new tab action and returns to the tool picker", async () => {
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    const panel = screen.getByRole("complementary");
    const actions = panel.querySelector(`.${testChatSidePanelStyles["chat-side-leading-actions"]}`);
    expect(actions?.nextElementSibling).toHaveClass(testChatSidePanelStyles["chat-side-tabs"]);
    const tab = within(panel).getByRole("tab", { name: "Files", selected: true });
    const tablist = within(panel).getByRole("tablist", { name: "Tool tabs" });
    expect(tablist).toHaveAttribute("aria-owns", tab.id);
    expect(within(tablist).queryByRole("button")).toBeNull();
    expect(actions?.querySelectorAll("button")[0]).toHaveAttribute("aria-label", "New tab");
    expect(actions?.querySelectorAll("button")[1]).toHaveAttribute("aria-label", "Close all tabs");
    await user.click(within(panel).getByRole("button", { name: "Close all tabs" }));
    expect(within(panel).queryAllByRole("tab")).toHaveLength(0);
    expect(within(panel).getByRole("button", { name: /Workspace files/ })).toBeVisible();
  });

  it("clears the selected thread lifecycle when closing all tabs", async () => {
    const user = userEvent.setup();
    const onThreadClose = vi.fn();
    render(<Harness initialThread onThreadClose={onThreadClose} />, { wrapper: createQueryWrapper().wrapper });
    const panel = screen.getByRole("complementary");
    await screen.findByRole("tab", { name: "Thread" });
    await user.click(within(panel).getByRole("button", { name: "Close all tabs" }));
    expect(onThreadClose).toHaveBeenCalledOnce();
    expect(within(panel).queryAllByRole("tab")).toHaveLength(0);
  });

  beforeEach(() => {
    localStorage.clear();
    vi.mocked(fetchBrowserSessions).mockResolvedValue([]);
    vi.mocked(fetchFileLocation).mockResolvedValue({
      absolute_path: "/workspace/Alice/README.md",
      directory: false,
      open_targets: [{ id: "system" }, { id: "app:/Applications/Code.app", label: "Visual Studio Code" }],
    });
    vi.mocked(openFileLocation).mockResolvedValue(undefined);
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      absolute_path: "/workspace/Alice",
      open_targets: [{ id: "system" }, { id: "terminal" }],
      entries: [
        { path: "docs", name: "docs", type: "dir" },
        { path: "README.md", name: "README.md", type: "file", size: 10 },
      ],
    });
    vi.mocked(fetchRoomFileMessages).mockResolvedValue([
      {
        id: "message",
        sender_id: "admin",
        content: "",
        created_at: "2026-10-14T00:00:00Z",
        attachments: [
          {
            id: "attachment-id",
            name: "report.pdf",
            media_type: "application/pdf",
            size_bytes: 30,
            kind: "file",
            created_at: "2026-10-14T00:00:00Z",
            sha256: "test",
            download_url: "/api/v1/attachments/attachment-id?token=test-capability",
          },
        ],
      },
    ]);
    vi.mocked(fetchRoomFiles).mockResolvedValue({
      items: [
        {
          id: "attachment-id",
          name: "report.pdf",
          media_type: "application/pdf",
          size_bytes: 30,
          message_id: "message",
        },
      ],
      from: 0,
      limit: 50,
      total: 1,
    });
  });
  it("loads only the selected file source when reopening attachments and searching the workspace", async ({
    onTestFinished,
  }) => {
    const user = userEvent.setup();
    const bridge = vi.spyOn(platform, "getDesktopBridge");
    vi.mocked(bridge, { partial: true }).mockReturnValue({});
    onTestFinished(() => bridge.mockRestore());
    const tab = openChatSideTab(initialChatSideState(), { id: "files", kind: "files" });
    localStorage.setItem(
      chatSidePanelKey("admin", conversation.id),
      serializeChatSideState({ ...tab, fileSource: "attachments" }),
    );
    vi.mocked(fetchWorkspaceDirectory).mockClear();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    expect(await screen.findByText("report.pdf")).toBeVisible();
    expect(fetchWorkspaceDirectory).not.toHaveBeenCalled();
    await user.click(screen.getByRole("tab", { name: "Workspace files" }));
    await screen.findByRole("button", { name: /^README.md/ });
    vi.mocked(fetchRoomFiles).mockClear();
    await user.type(screen.getByRole("searchbox", { name: "Search files" }), "docs");
    expect(screen.queryByRole("button", { name: /^README.md/ })).toBeNull();
    expect(fetchRoomFiles).not.toHaveBeenCalled();
  });
  it.each([true, false])("only hides dot entries on a mounted Drive (mounted=%s)", async (mounted) => {
    const user = userEvent.setup();
    const controller = {
      sidebarProps: { authStatus: { ...emptyAuthStatus(), authenticated: true, user_id: "alice" } },
    } as WorkspaceController;
    const view = (id: string) => (
      <WorkspaceControllerProvider controller={controller}>
        <Harness room={{ ...conversation, id }} />
      </WorkspaceControllerProvider>
    );
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      ...(mounted ? { drive_root: "/drive/alice" } : {}),
      absolute_path: mounted ? "/drive/alice/Reports" : "/Users/alice/Reports",
      entries: [
        { type: "dir", name: ".config", path: ".config" },
        { type: "file", name: "._sample.txt", path: "._sample.txt" },
      ],
    });
    const first = render(view("drive-visibility"), { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    if (mounted) {
      const reveal = await screen.findByRole("button", { name: "Show hidden files and folders" });
      expect(screen.queryByTitle("._sample.txt")).toBeNull();
      expect(screen.queryByRole("button", { name: ".config" })).toBeNull();
      await user.click(reveal);
    }
    expect(await screen.findByTitle("._sample.txt")).toBeVisible();
    expect(screen.getByRole("button", { name: ".config" })).toBeVisible();
    first.unmount();
    render(view("another-drive-room"), { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    expect(await screen.findByTitle("._sample.txt")).toBeVisible();
  });
  it("applies hidden folder visibility to children of a mounted workspace, leaving attachments visible", async () => {
    const user = userEvent.setup();
    const controller = {
      sidebarProps: { authStatus: { ...emptyAuthStatus(), authenticated: true, user_id: "alice" } },
    } as WorkspaceController;
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      drive_root: "/mount/alice",
      absolute_path: "/mount/alice/.private/projects",
      entries: [{ name: "public.md", path: "public.md", type: "file" }],
    });
    vi.mocked(fetchRoomFileMessages).mockResolvedValue([
      {
        id: "msg",
        sender_id: "admin",
        content: "",
        created_at: "2026-12-12T00:00:00Z",
        attachments: [
          {
            id: "id",
            name: ".report.pdf",
            kind: "file",
            media_type: "application/pdf",
            size_bytes: 2,
            created_at: "2026-12-12T00:00:00Z",
            sha256: "test",
            download_url: "/api/v1/attachments/id",
          },
        ],
      },
    ]);
    render(
      <WorkspaceControllerProvider controller={controller}>
        <Harness />
      </WorkspaceControllerProvider>,
      { wrapper: createQueryWrapper().wrapper },
    );
    await user.click(screen.getByRole("button", { name: "Files" }));
    expect(await screen.findByRole("button", { name: "Show hidden files and folders" })).toBeVisible();
    expect(screen.queryByTitle("public.md")).toBeNull();
    await user.click(screen.getByRole("tab", { name: "Conversation attachments" }));
    expect(await screen.findByText(".report.pdf")).toBeVisible();
  });
  it("opens HTML workspace files in the right browser and reloads their source", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      entries: [{ path: "game.html", name: "game.html", type: "file", size: 100 }],
    });
    let html = "<canvas></canvas><script>startGame()</script>";
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (resource) => {
      if (String(resource).endsWith("/computer-use")) return new Response(null, { status: 404 });
      return new Response(html, { headers: { "Content-Type": "text/html" } });
    });
    const previewURL = new URL("html-preview.html", document.baseURI).href;
    const view = render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    try {
      await user.click(screen.getByRole("button", { name: "Files" }));
      await user.click(await screen.findByRole("button", { name: /^game.html/ }));
      const initialFrame = await screen.findByTitle("Browser");
      expect(initialFrame).toHaveAttribute("src", previewURL);
      expect(initialFrame).toHaveAttribute("sandbox", "allow-scripts allow-forms");
      expect(initialFrame).toHaveAttribute("referrerpolicy", "no-referrer");
      expect(screen.queryByTitle("HTML preview document")).not.toBeInTheDocument();
      expect(screen.getByRole("textbox", { name: "Web address" })).toBeInTheDocument();
      expect(fetchMock).toHaveBeenCalledWith(
        expect.stringContaining("workspace/content?path=game.html"),
        expect.objectContaining({ credentials: "same-origin" }),
      );
      html = "<h1>Updated</h1>";
      await user.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(screen.getByTitle("Browser")).not.toBe(initialFrame));
      const refreshed = screen.getByTitle<HTMLIFrameElement>("Browser");
      const post = vi.spyOn(refreshed.contentWindow!, "postMessage");
      window.dispatchEvent(
        new MessageEvent("message", {
          source: refreshed.contentWindow,
          data: { type: "csgclaw:html-preview-ready" },
          origin: "null",
        }),
      );
      expect(post).toHaveBeenCalledExactlyOnceWith({ type: "csgclaw:html-preview", html: "<h1>Updated</h1>" }, "*");
      const address = screen.getByRole("textbox", { name: "Web address" });
      await user.clear(address);
      await user.type(address, "https://example.org/{Enter}");
      expect(screen.getByRole("tab", { name: "example.org" })).toHaveAttribute("aria-selected", "true");
      const gameTab = screen.getByRole("tab", { name: "game.html" });
      const gamePanel = document.getElementById(gameTab.getAttribute("aria-controls")!)!;
      expect(gamePanel).not.toBeVisible();
      expect(within(gamePanel).getByTitle("Browser")).toBe(refreshed);
      await user.click(screen.getByRole("tab", { name: "game.html" }));
      expect(screen.getByRole("textbox", { name: "Web address" })).toHaveValue(previewURL);
      await user.click(screen.getByRole("button", { name: "Close tab game.html" }));
      expect(screen.getByRole("tab", { name: "Files" })).toHaveAttribute("aria-selected", "true");
      expect(refreshed).not.toBeInTheDocument();
    } finally {
      view.unmount();
      fetchMock.mockRestore();
    }
  });

  it("retains tabs on collapse, restores per-conversation state, and does not persist capabilities", async () => {
    mockManualBrowser();
    const user = userEvent.setup();
    const wrapper = createQueryWrapper().wrapper;
    const view = render(<Harness />, { wrapper });
    expect(screen.getByRole("complementary", { hidden: true })).not.toBeVisible();
    await user.click(screen.getByRole("button", { name: "Files" }));
    await screen.findByRole("button", { name: /^README.md/ });
    const panel = screen.getByRole("complementary");
    expect(
      within(panel)
        .getByRole("tab", { name: "Files" })
        .querySelector(`.${testChatSidePanelStyles["chat-side-folder-icon"]}`),
    ).toHaveAttribute("aria-hidden", "true");
    expect(within(panel).getByRole("searchbox", { name: "Search files" })).toHaveAttribute("data-size", "sm");
    await user.click(within(panel).getByRole("tab", { name: "Conversation attachments" }));
    await screen.findByRole("button", { name: /^report.pdf/ });
    await user.click(within(panel).getByRole("button", { name: "Collapse sidebar" }));
    expect(panel).not.toBeVisible();
    await user.click(screen.getByRole("button", { name: "Files" }));
    expect(within(panel).getByRole("tab", { name: "Files" })).toHaveAttribute("aria-selected", "true");
    await user.click(screen.getByRole("button", { name: "Browser" }));
    const address = screen.getByRole("textbox", { name: "Web address" });
    await user.type(address, "javascript:alert(1)");
    await user.keyboard("{Enter}");
    expect(screen.getByRole("alert")).toHaveTextContent("Enter a valid HTTP or HTTPS URL");
    await user.clear(address);
    await user.type(address, "https://example.org/");
    await user.keyboard("{Enter}");
    expect(openUserBrowser).toHaveBeenCalledExactlyOnceWith(conversation.id, "https://example.org/");
    expect(await screen.findByRole("region", { name: "Agent browser" })).toBeVisible();
    const stored = Object.keys(localStorage)
      .filter((key) => key.includes("chatSidePanel.v1"))
      .map((key) => localStorage.getItem(key))
      .join("");
    expect(stored).not.toContain("downloadURL");
    expect(stored).not.toContain("manual-browser-capability");
    expect(stored).not.toContain("test-capability");
    view.unmount();
    render(<Harness />, { wrapper });
    expect(await screen.findByRole("tab", { name: "example.org" })).toHaveAttribute("aria-selected", "true");
    expect(openUserBrowser).toHaveBeenCalledTimes(1);
    vi.mocked(fetchBrowserSessions).mockResolvedValue([]);
    await user.click(screen.getByRole("button", { name: "Close tab example.org" }));
    await waitFor(() => expect(closeBrowserSession).toHaveBeenCalledWith(conversation.id, "manual-browser"));
    expect(screen.getByRole("tab", { name: "Files" })).toHaveAttribute("aria-selected", "true");
  });
  it("updates conversation attachments when a message adds a file without refetching for text-only messages", async () => {
    const user = userEvent.setup();
    const initialMessage = {
      id: "message",
      sender_id: "admin",
      content: "",
      created_at: "2026-10-14T00:00:00Z",
      attachments: [
        {
          id: "attachment-id",
          name: "report.pdf",
          media_type: "application/pdf",
          size_bytes: 30,
          kind: "file",
          created_at: "2026-10-14T00:00:00Z",
          sha256: "test",
          download_url: "/api/v1/attachments/attachment-id?token=test-capability",
        },
      ],
    };
    const textMessage = {
      id: "text-message",
      sender_id: "admin",
      content: "Hello",
      created_at: "2026-10-14T00:01:00Z",
      attachments: [],
    };
    const uploadedMessage = {
      id: "upload-message",
      sender_id: "admin",
      content: "",
      created_at: "2026-10-14T00:02:00Z",
      attachments: [
        {
          id: "new-attachment-id",
          name: "new-image.svg",
          media_type: "image/svg+xml",
          size_bytes: 42,
          kind: "file",
          created_at: "2026-10-14T00:02:00Z",
          sha256: "new-test",
          download_url: "/api/v1/attachments/new-attachment-id?token=new-capability",
        },
      ],
    };
    vi.mocked(fetchRoomFileMessages).mockResolvedValue([initialMessage]);
    const view = render(<Harness room={{ ...conversation, messages: [initialMessage] }} />, {
      wrapper: createQueryWrapper().wrapper,
    });
    await user.click(screen.getByRole("button", { name: "Files" }));
    await user.click(screen.getByRole("tab", { name: "Conversation attachments" }));
    await screen.findByRole("button", { name: /^report.pdf/ });
    const initialFetches = vi.mocked(fetchRoomFileMessages).mock.calls.length;

    view.rerender(<Harness room={{ ...conversation, messages: [initialMessage, textMessage] }} />);
    expect(fetchRoomFileMessages).toHaveBeenCalledTimes(initialFetches);

    vi.mocked(fetchRoomFileMessages).mockResolvedValue([initialMessage, textMessage, uploadedMessage]);
    view.rerender(<Harness room={{ ...conversation, messages: [initialMessage, textMessage, uploadedMessage] }} />);
    await screen.findByRole("button", { name: /^new-image.svg/ });
    expect(vi.mocked(fetchRoomFileMessages).mock.calls.length).toBeGreaterThan(initialFetches);
  });
  it("returns to the file directory after closing a file preview beside a browser tab", async () => {
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    await screen.findByRole("button", { name: /^README.md/ });
    await user.click(screen.getByRole("button", { name: "Browser" }));
    await user.click(screen.getByRole("tab", { name: "Files" }));
    await user.click(screen.getByRole("button", { name: /^README.md/ }));
    expect(screen.getByRole("tab", { name: "README.md" })).toHaveAttribute("aria-selected", "true");
    expect(
      screen
        .getByRole("tab", { name: "README.md" })
        .querySelector(`.${testChatSidePanelStyles["chat-side-file-icon"]}`),
    ).toBeInTheDocument();
    const closePreview = screen.getByRole("button", { name: "Close tab README.md" });
    expect(closePreview).toHaveAttribute("data-csg-control", "button");
    await user.click(closePreview);
    expect(screen.getByRole("tab", { name: "Files" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("button", { name: /^README.md/ })).toBeVisible();
  });
  it("keeps an earlier output menu when a remote member joins the group", async () => {
    vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
    try {
      const user = userEvent.setup();
      const local = { ...conversation, is_direct: false, configuration: { workspace_dir: "/shared" } };
      const peers = [{ ...agents[0], runtime_kind: "codex" }];
      const view = render(<Harness previousOutput room={local} availableAgents={peers} />, {
        wrapper: createQueryWrapper().wrapper,
      });
      view.rerender(
        <Harness previousOutput room={{ ...local, members: [...local.members, "remote"] }} availableAgents={peers} />,
      );
      vi.mocked(fetchFileLocation).mockClear();
      await user.click(screen.getByRole("link", { name: "Earlier output" }));
      expect(await screen.findByRole("menuitem", { name: "Copy file contents" })).toBeVisible();
      expect(fetchFileLocation).toHaveBeenCalledWith(
        local.id,
        expect.objectContaining({ agent_id: "alice", path: "previous.md" }),
        "",
        expect.any(AbortSignal),
        "/shared",
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("preserves sidebar references in a local shared workspace draft", async () => {
    vi.stubGlobal("csgclawDesktop", { getFilePath: () => "" });
    try {
      const user = userEvent.setup();
      const room = { ...conversation, is_direct: false, configuration: { workspace_dir: "/shared" } };
      const peers = [{ ...agents[0], runtime_kind: "codex" }];
      render(<Harness room={room} availableAgents={peers} />, { wrapper: createQueryWrapper().wrapper });
      const editor = screen.getByRole("textbox");
      await user.click(editor);
      await user.click(screen.getByRole("button", { name: "Files" }));
      await user.click(await screen.findByRole("button", { name: "Reference file README.md" }));
      await waitFor(() =>
        expect(parseComposerSegments(editor)).toContainEqual(
          expect.objectContaining({
            type: "file",
            reference: expect.objectContaining({ agent_id: "alice", path: "README.md" }),
          }),
        ),
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("inserts a source-bound file reference at the saved caret without losing surrounding text", async () => {
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    const editor = screen.getByRole("textbox");
    editor.textContent = "before after";
    editor.focus();
    const range = document.createRange();
    range.setStart(editor.firstChild!, 7);
    range.collapse(true);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    act(() => document.dispatchEvent(new Event("selectionchange")));
    await user.click(screen.getByRole("button", { name: "Files" }));
    const button = await screen.findByRole("button", { name: "Reference file README.md" });
    await user.click(button);
    await waitFor(() => expect(editor).toHaveTextContent("before @README.md after"));
    expect(parseComposerSegments(editor)).toContainEqual({
      type: "file",
      text: "@README.md",
      reference: { source: "workspace", agent_id: "alice", path: "README.md", name: "README.md", label: "README.md" },
    });
  });

  it("keeps workspace queries separate for tasks using the same Agent", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchWorkspaceDirectory).mockImplementation(async (_agent, _path, _signal, roomID) => ({
      entries: [{ path: `${roomID}.md`, name: `${roomID}.md`, type: "file" }],
    }));
    const view = render(<Harness room={{ ...conversation, id: "first-task" }} />, {
      wrapper: createQueryWrapper().wrapper,
    });
    await user.click(screen.getByRole("button", { name: "Files" }));
    await screen.findByRole("button", { name: /^first-task.md/ });
    view.rerender(<Harness room={{ ...conversation, id: "second-task" }} />);
    await user.click(screen.getByRole("button", { name: "Files" }));
    await screen.findByRole("button", { name: /^second-task.md/ });
    expect(screen.queryByRole("button", { name: /^first-task.md/ })).not.toBeInTheDocument();
    expect(fetchWorkspaceDirectory).toHaveBeenCalledWith(
      "alice",
      "",
      expect.any(AbortSignal),
      "second-task",
      undefined,
    );
  });
  it("defaults to latest workspace files and lets users sort by name", async () => {
    vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
      entries: [
        { path: "a.md", name: "a.md", type: "file", modified_at: "2026-10-01T10:00:00Z" },
        { path: "b.md", name: "b.md", type: "file", modified_at: "2026-10-02T10:00:00Z" },
      ],
    });
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    await screen.findByRole("button", { name: /^a.md/ });
    const fileOrder = () => screen.getAllByRole("button", { name: /^[ab]\.md/ }).map((item) => item.textContent);
    expect(fileOrder()[0]).toContain("b.md");
    await user.click(screen.getByRole("combobox", { name: "Sort files" }));
    await user.click(screen.getByRole("option", { name: "Name A–Z" }));
    expect(fileOrder()[0]).toContain("a.md");
  });

  it("supports application maximum size and gives Escape precedence to restoring layout", async () => {
    const user = userEvent.setup();
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    await user.click(screen.getByRole("button", { name: "Files" }));
    const panel = screen.getByRole("complementary");
    await user.click(within(panel).getByRole("button", { name: "Maximize sidebar" }));
    expect(panel).toHaveAttribute("data-layout", "maximized");
    fireEvent.keyDown(window, { key: "Escape" });
    expect(panel).not.toHaveAttribute("data-layout", "maximized");
    expect(panel).toBeVisible();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(panel).not.toBeVisible();
  });
});

it("opens the Agent's live browser in its chat and closes the shared session with its tab", async () => {
  localStorage.clear();
  vi.mocked(fetchBrowserSessions).mockResolvedValue([
    {
      id: "shared-browser",
      room_id: conversation.id,
      url: "https://example.test/form",
      title: "Form",
      revision: 1,
      width: 1280,
      height: 800,
      can_go_back: false,
      can_go_forward: false,
    },
  ]);
  const user = userEvent.setup();
  const { wrapper } = createQueryWrapper();
  render(<Harness />, { wrapper });
  expect(await screen.findByRole("region", { name: "Agent browser" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Close tab example.test" }));
  await waitFor(() => expect(closeBrowserSession).toHaveBeenCalledWith(conversation.id, "shared-browser"));
  expect(screen.queryByRole("region", { name: "Agent browser" })).not.toBeInTheDocument();
  vi.mocked(fetchBrowserSessions).mockResolvedValue([]);
});

it("requests navigation space when keyboard resizing reaches the conversation minimum", async () => {
  const original = HTMLElement.prototype.getBoundingClientRect;
  const measure = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
    this: HTMLElement,
  ) {
    return this.classList.contains("chat-panel") ? new DOMRect(0, 0, 1000, 800) : original.call(this);
  });
  const collapse = vi.fn();
  const unsubscribe = subscribeSidebarAutoCollapse(collapse);
  try {
    render(<Harness />, { wrapper: createQueryWrapper().wrapper });
    fireEvent.click(screen.getByRole("button", { name: "Browser" }));
    const resize = await screen.findByRole("separator", { name: "Resize sidebar" });
    for (let i = 0; i < 8; i++) fireEvent.keyDown(resize, { key: "ArrowLeft" });
    expect(collapse).toHaveBeenCalled();
  } finally {
    unsubscribe();
    measure.mockRestore();
  }
});

it.each(["refreshed", "messages", "missing"] as const)(
  "restores a historical citation by ID (%s)",
  async (location) => {
    const room = { ...conversation, id: "historical-source-" + location };
    const snippet = "Historical citation fixture.";
    const source = { id: "old", sender_id: "alice", content: 'Reference ([document][1])\n[1]: "' + snippet + '"' };
    vi.mocked(fetchMessagePageRequest)
      .mockReset()
      .mockResolvedValue({
        messages: location === "messages" ? [source] : [],
        refreshed: location === "refreshed" ? [source] : [],
        has_more: true,
      });
    const tab = { kind: "sources" as const, id: "source", activeID: "1", messageID: "old" };
    localStorage.setItem(
      chatSidePanelKey("admin", room.id),
      serializeChatSideState(openChatSideTab(initialChatSideState(), tab)),
    );
    render(<Harness room={room} />, { wrapper: createQueryWrapper().wrapper });
    expect(await screen.findByText(location === "missing" ? t("citationSourceUnavailable") : snippet)).toBeVisible();
    expect(fetchMessagePageRequest).toHaveBeenCalledExactlyOnceWith(room.id, {
      limit: 1,
      refreshIDs: ["old"],
      signal: expect.any(AbortSignal),
    });
  },
);

test.each(["personal-alice", "legacy-alice"])("hides %s files and previews on account change", async (id) => {
  const user = userEvent.setup();
  const room = {
    ...conversation,
    id: `drive-owner-switch-${id}`,
    configuration: { drive_id: id, workspace_dir: "/drive/alice" },
  };
  vi.mocked(getPersonalDrive).mockResolvedValue({
    drive_id: "personal-alice",
    legacy_drive_ids: ["legacy-alice"],
    user_id: "alice",
    mount_point: "/drive/alice",
    can_open_locally: true,
  });
  vi.mocked(fetchWorkspaceDirectory).mockResolvedValue({
    path: "",
    entries: [{ path: "owner-file.txt", name: "owner-file.txt", type: "file" }],
  });
  function view(userID: string) {
    const controller = {
      sidebarProps: { authStatus: { ...emptyAuthStatus(), authenticated: !!userID, user_id: userID } },
    } as WorkspaceController;
    return (
      <WorkspaceControllerProvider controller={controller}>
        <Harness room={room} />
      </WorkspaceControllerProvider>
    );
  }
  const rendered = render(view("alice"), { wrapper: createQueryWrapper().wrapper });
  await user.click(screen.getByRole("button", { name: "Files" }));
  await user.click(await screen.findByTitle("owner-file.txt"));
  expect(await screen.findByRole("tab", { name: /owner-file.txt/ })).toBeInTheDocument();
  vi.mocked(getPersonalDrive).mockResolvedValue({
    drive_id: "personal-bob",
    user_id: "bob",
    mount_point: "/drive/bob",
    can_open_locally: true,
  });
  rendered.rerender(view("bob"));
  expect(screen.queryByRole("tab", { name: /owner-file.txt/ })).not.toBeInTheDocument();
  expect(
    await screen.findByText("Sign in with the drive account used to create this conversation."),
  ).toBeInTheDocument();
  expect(screen.queryByText("owner-file.txt")).not.toBeInTheDocument();
  rendered.rerender(view(""));
  expect(screen.queryByText("owner-file.txt")).not.toBeInTheDocument();
});

it("keeps Scion issues, files and reviews as peer views when switching and closing temporary tabs", async () => {
  const user = userEvent.setup();
  vi.spyOn(scion, "scionReviews").mockResolvedValue({ reviews: [], truncated: false });
  vi.spyOn(scion, "scionRefs").mockResolvedValue({ default_branch: "", branches: [] });
  const room = { ...conversation, id: "scion-peer-panels", is_direct: false, scion_repository: "acme/demo" };
  render(
    <ScionContext.Provider
      value={{ cite: vi.fn(), selected: () => false, binary: () => undefined, receipt: () => null }}
    >
      <Harness room={room} hasRoomTasks />
    </ScionContext.Provider>,
    { wrapper: createQueryWrapper().wrapper },
  );
  const button = (name: string) => screen.getByRole("button", { name });
  const views = [t("scionTasks"), t("scionFiles"), t("scionReviews")];
  for (const name of views) {
    await user.click(button(name));
    expect(button(name)).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByRole("tablist")).toBeNull();
  }
  const search = screen.getByRole("textbox", { name: t("scionReviewSearch") });
  await user.type(search, "demo");
  await user.click(button(t("scionFiles")));
  expect(search).not.toBeVisible();
  expect(screen.queryByRole("tab", { name: t("scionReviews") })).toBeNull();
  expect(screen.getByRole("heading", { name: t("chatFiles") })).toBeVisible();
  await user.click(button(t("chatSideNew")));
  expect(screen.queryByText(t("scionReviewsHint"))).toBeNull();
  await user.click(screen.getByRole("button", { name: /^Close tab / }));
  expect(button(t("scionFiles"))).toHaveAttribute("aria-pressed", "true");
  await user.click(button(t("chatSideNew")));
  await user.click(button(t("chatSideCloseAll")));
  expect(button(t("scionFiles"))).toHaveAttribute("aria-pressed", "true");
  await user.click(button(t("scionReviews")));
  expect(search).toBeVisible();
  expect(search).toHaveValue("demo");
  await user.click(button(t("scionReviews")));
  expect(search).not.toBeVisible();
  await user.click(button(t("scionTasks")));
  expect(screen.queryByRole("tablist")).toBeNull();
  expect(screen.getByText("Current room task board")).toBeVisible();
});
