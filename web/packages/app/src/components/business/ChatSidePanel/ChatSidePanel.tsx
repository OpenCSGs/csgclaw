import { useWorkspaceDirectory } from "@/hooks/workspace/useWorkspaceDirectory";
import { SidebarChevronIcon } from "@/components/business/Icons";
import { requestSidebarAutoCollapse } from "@/shared/layout/sidebarAutoCollapse";
import chatSidePanelStyles from "./ChatSidePanel.module.css";
import { createUUID } from "@/shared/lib/uuid";
import { WorkspacePathActions } from "./WorkspacePathActions";
import { ScionContext, RoomHeaderHost } from "@/components/business/ScionContext";
import {
  useLayoutEffect,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  CircleDot,
  CopyX,
  ChevronRight,
  BookOpen,
  FileText,
  Folder,
  FolderGit2,
  GitPullRequest,
  Globe,
  LayoutGrid,
  ListTodo,
  Maximize2,
  MessageSquare,
  Minimize2,
  Plus,
  X,
} from "lucide-react";
import { Button } from "@/components/ui";
import { PanelTooltip } from "./PanelTooltip";
import { FolderIcon } from "@/components/business/FileTypeIcon";
import { documentPreviewKind } from "@/components/business/DocumentPreviewPanel";
import { FilePreview } from "./FilePreview";
import { ConversationActivityPanel } from "@/components/business/ConversationActivityPanel";
import { CitationSources } from "@/components/business/MessageContent";
import { attachmentCapability, filePreviewItem, transcriptRoomFiles } from "@/api/chatFiles";
import { useRoomFileReader } from "./useRoomFileReader";
import {
  CHAT_SIDE_MIN_WIDTH,
  CHAT_CONVERSATION_MIN_WIDTH,
  CHAT_OVERLAY_CONTAINER_WIDTH,
  SCION_PAGE_TAB_ID,
  clampChatSideWidth,
  closeChatSideTab,
  type ChatSideTab,
} from "@/models/chatSidePanel";
import { parseCitationDocument } from "@/models/citations";
import { fetchMessagePageRequest } from "@/api/im";
import { usesCollaborationTranscript } from "@/models/collaborationTranscript";
import type { AttachmentPreviewItem } from "@/models/attachments";
import type { AgentLike } from "@/models/agents";
import type { IMConversation, LocaleCode, ThreadSelection, TranslateFn, UsersById } from "@/models/conversations";
import type { CitationSelection } from "@/components/business/MessageContent";
import { CHAT_SIDE_PANEL_WIDTH_STORAGE_KEY } from "@/shared/storage/keys";
import { isScionPanel, scionPanelLabels } from "./scionPanels";
import { ScionFiles } from "./ScionFiles";
import { ScionReviews } from "@/components/business/ConversationWorkspace/RoomTaskPanel";
import { FilesTab } from "./FilesTab";
import { BrowserTab } from "./BrowserTab";
import { AgentBrowserTab } from "@/components/business/AgentBrowserTab";
import { chatSidePanelKey } from "./useChatSidePanel";
import { activeBrowser } from "@/shared/storage/activeBrowser";
import { getDesktopBridge } from "@/shared/platform/desktopBridge";
import { openUserBrowser, closeBrowserSession } from "@/api/browser";
import { useRoomBrowsers } from "./useRoomBrowsers";
import type { ChatFileScope, ReferenceFile } from "./types";
import type { ChatSidePanelController } from "./useChatSidePanel";

export type ChatSidePanelProps = {
  controller: ChatSidePanelController;
  fileScope: ChatFileScope;
  conversation?: IMConversation;
  toolKinds?: readonly ChatToolKind[];
  agents: AgentLike[];
  usersById: UsersById;
  locale: LocaleCode;
  t: TranslateFn;
  onReference: ReferenceFile;
  onScionFileReference?: (path: string, url: string) => void;
  onPreview: (item: AttachmentPreviewItem) => void;
  onSources?: (selection: CitationSelection) => void;
  onCollapse: () => void;
  activeThreadSelection?: ThreadSelection | null;
  threadPanel?: ReactNode;
  roomTasksPanel?: ReactNode;
  activityActive?: boolean;
  suspended?: boolean;
  onThreadSelect?: (rootID: string) => void;
  onThreadClose?: () => void;
};

export type ChatToolKind = "files" | "browser" | "activity" | "tasks" | "reviews";

const DEFAULT_PANEL_WIDTH = 496;

function readWidth() {
  try {
    return Number(localStorage.getItem(CHAT_SIDE_PANEL_WIDTH_STORAGE_KEY)) || DEFAULT_PANEL_WIDTH;
  } catch {
    return DEFAULT_PANEL_WIDTH;
  }
}

export function ChatSidePanel({
  controller,
  fileScope,
  conversation,
  toolKinds,
  agents,
  usersById,
  locale,
  t,
  onReference,
  onScionFileReference,
  onPreview,
  onSources,
  onCollapse,
  activeThreadSelection,
  threadPanel,
  roomTasksPanel,
  activityActive = true,
  suspended = false,
  onThreadSelect,
  onThreadClose,
}: ChatSidePanelProps) {
  const roomID = fileScope.roomID;
  const kinds: readonly ChatToolKind[] = toolKinds ?? [
    "files",
    "browser",
    "activity",
    ...(roomTasksPanel ? ["tasks" as const] : []),
    ...(conversation?.scion_repository ? ["reviews" as const] : []),
  ];
  const panelRef = useRef<HTMLElement>(null);
  const roomActions = useContext(ScionContext);
  const compact = Boolean(roomActions && fileScope.scionRepository);
  const [headerHost, setHeaderHost] = useState<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(readWidth);
  const [containerWidth, setContainerWidth] = useState(0);
  const [maximized, setMaximized] = useState(false);
  const [resizing, setResizing] = useState(false);
  const drag = useRef<{ pointerID: number; x: number; width: number } | null>(null);
  const { state: savedState, patch, openTab, closeTab, replaceTab } = controller;
  const availableState = savedState.tabs.reduce(
    (current, tab) =>
      (tab.kind === "tasks" || tab.kind === "reviews") && !kinds.includes(tab.kind)
        ? closeChatSideTab(current, tab.id)
        : current,
    savedState,
  );
  // Older rooms can store a drive path without a drive ID. Confirm access before restoring their previews.
  const verifySavedPath = Boolean(
    conversation?.configuration?.workspace_dir &&
    !conversation.configuration.drive_id &&
    availableState.tabs.some((tab) => tab.kind === "file" && tab.reference?.source === "workspace"),
  );
  const savedRoot = useWorkspaceDirectory(fileScope, fileScope.defaultAgentID, "", verifySavedPath);
  const state =
    fileScope.workspaceAccess?.allowed === false || (verifySavedPath && !savedRoot.data)
      ? availableState.tabs.reduce(
          (current, tab) =>
            tab.kind === "file" && tab.reference?.source === "workspace" ? closeChatSideTab(current, tab.id) : current,
          availableState,
        )
      : availableState;
  const [browserError, setBrowserError] = useState(false);
  const [closingBrowser, setClosingBrowser] = useState(false);
  const browsers = useRoomBrowsers(
    roomID,
    state.open && !suspended && state.tabs.some((tab) => tab.kind === "browser" && tab.id === state.activeID),
  );
  const preferenceKey = chatSidePanelKey(fileScope.userID, roomID);
  const manualTokens = useRef(new Map<string, string>());
  const openingManual = useRef(new Set<string>());
  const attemptedManual = useRef(new Set<string>());
  async function openManual(tab: Extract<ChatSideTab, { kind: "browser" }>, url: string, explicit = false) {
    const attemptKey = `${roomID}\0${tab.id}\0${url}`;
    if (!explicit && attemptedManual.current.has(attemptKey)) return;
    attemptedManual.current.add(attemptKey);
    if (openingManual.current.has(tab.id)) return;
    openingManual.current.add(tab.id);
    try {
      const control = await openUserBrowser(roomID, url);
      manualTokens.current.set(control.session.id, control.token);
      replaceTab(
        {
          id: "agent-browser:" + control.session.id,
          kind: "browser",
          url: control.session.url,
          browserID: control.session.id,
        },
        tab.id,
      );
      void browsers.refetch();
    } catch {
      setBrowserError(true);
    } finally {
      openingManual.current.delete(tab.id);
    }
  }
  useEffect(() => {
    if (getDesktopBridge()) return;
    for (const tab of state.tabs) {
      if (tab.kind === "browser" && tab.id !== SCION_PAGE_TAB_ID && !tab.browserID && tab.url)
        void openManual(tab, tab.url);
    }
  }, [state.tabs, roomID]);
  const knownBrowsers = useRef({ roomID, ids: new Set<string>() });
  useEffect(() => {
    if (knownBrowsers.current.roomID !== roomID) knownBrowsers.current = { roomID, ids: new Set() };
    if (!browsers.data) return;
    const sessions = browsers.data;
    const preferred =
      knownBrowsers.current.ids.size === 0 && sessions.every((session) => session.host === "server")
        ? activeBrowser(preferenceKey)
        : null;
    const added = sessions.filter((session) => !knownBrowsers.current.ids.has(session.id));
    sessions.forEach((session) => knownBrowsers.current.ids.add(session.id));
    patch((current) => {
      let next = current;
      for (const tab of current.tabs) {
        if (tab.kind !== "browser" || !tab.browserID) continue;
        const session = sessions.find((session) => session.id === tab.browserID);
        if (!session) {
          const tabs = next.tabs.filter((item) => item.id !== tab.id);
          next = { ...next, tabs, activeID: next.activeID === tab.id ? (tabs.at(-1)?.id ?? "") : next.activeID };
        } else if (session.url !== tab.url) {
          next = { ...next, tabs: next.tabs.map((item) => (item.id === tab.id ? { ...tab, url: session.url } : item)) };
        }
      }
      for (const session of added) {
        const id = `agent-browser:${session.id}`;
        next = {
          ...next,
          tabs: [
            ...next.tabs.filter((tab) => tab.id !== id),
            { id, kind: "browser", url: session.url, browserID: session.id },
          ],
          activeID: id,
          open: true,
        };
      }
      if (preferred && added.some((session) => session.id === preferred))
        next = { ...next, activeID: "agent-browser:" + preferred };
      return next;
    });
  }, [browsers.data, roomID, patch, preferenceKey]);
  useEffect(() => {
    const selected = browsers.data?.find(
      (session) => session.host === "server" && state.activeID === "agent-browser:" + session.id,
    );
    if (selected) activeBrowser(preferenceKey, selected.id);
  }, [browsers.data, preferenceKey, state.activeID]);
  const visible = state.open && !suspended;
  const overlay = containerWidth > 0 && containerWidth < CHAT_OVERLAY_CONTAINER_WIDTH;
  useEffect(() => {
    setMaximized(false);
  }, [roomID]);
  useEffect(() => {
    if (!controller.state.open) setMaximized(false);
  }, [controller.state.open]);
  const actualWidth = clampChatSideWidth(width, containerWidth);
  useLayoutEffect(() => {
    const parent = panelRef.current?.parentElement;
    if (!compact || !parent) return;
    parent.style.setProperty("--room-panel-width", actualWidth + "px");
    return () => {
      parent.style.removeProperty("--room-panel-width");
    };
  }, [actualWidth, compact]);
  const autoCollapseArmed = useRef(true);
  const requestRoom = (nextWidth: number) => {
    if (autoCollapseArmed.current && containerWidth > 0 && containerWidth - nextWidth <= CHAT_CONVERSATION_MIN_WIDTH) {
      autoCollapseArmed.current = false;
      requestSidebarAutoCollapse();
    }
  };
  useEffect(() => {
    if (!visible) autoCollapseArmed.current = true;
    else if (
      autoCollapseArmed.current &&
      containerWidth > 0 &&
      containerWidth - actualWidth <= CHAT_CONVERSATION_MIN_WIDTH
    ) {
      autoCollapseArmed.current = false;
      requestSidebarAutoCollapse();
    }
  }, [visible, containerWidth, actualWidth]);
  const active = state.tabs.find((tab) => tab.id === state.activeID);
  const core = compact && !!active && isScionPanel(active);
  const visibleTabs = compact ? state.tabs.filter((tab) => !isScionPanel(tab)) : state.tabs;
  const lastPanel = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (core) lastPanel.current = active.id;
  }, [core, active?.id]);
  useEffect(() => {
    if (visible)
      panelRef.current
        ?.querySelector('[role="tab"][aria-selected="true"]')
        ?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [visible, state.activeID, actualWidth, containerWidth, overlay, maximized]);
  useEffect(() => {
    const parent = panelRef.current?.parentElement;
    if (!parent) return;
    const measure = () => setContainerWidth(parent.getBoundingClientRect().width);
    measure();
    const observer = typeof ResizeObserver !== "undefined" ? new ResizeObserver(measure) : null;
    observer?.observe(parent);
    window.addEventListener("resize", measure);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, []);
  // Follow explicit selections only. Tab changes and live reply updates must not take focus back.
  useEffect(() => {
    if (activeThreadSelection?.roomID === roomID)
      openTab({ id: "thread", kind: "thread", rootID: activeThreadSelection.rootID });
  }, [activeThreadSelection, openTab, roomID]);

  const activeThreadRootID = activeThreadSelection?.rootID;
  const threadRoot = active?.kind === "thread" ? active.rootID : "";
  const threadActivation = useRef<{ roomID: string; rootID: string } | null>(null);
  useEffect(() => {
    const rootID = state.open ? threadRoot : "";
    const previous = threadActivation.current;
    const firstForRoom = previous?.roomID !== roomID;
    const changed = firstForRoom || previous.rootID !== rootID;
    threadActivation.current = { roomID: roomID, rootID };
    // Restore on activation only. A root selected by the main conversation wins
    // while its tab catches up, including a persisted tab on initial mounting.
    if (changed && rootID && activeThreadRootID !== rootID && (!firstForRoom || !activeThreadRootID))
      onThreadSelect?.(rootID);
  }, [state.open, threadRoot, onThreadSelect, activeThreadRootID, roomID]);

  useEffect(() => {
    if (!visible) return;
    const parent = panelRef.current?.parentElement;
    const siblings = Array.from(parent?.children ?? []).filter(
      (node): node is HTMLElement =>
        node instanceof HTMLElement && node !== panelRef.current && !(compact && node.matches(".chat-header")),
    );
    if (maximized || overlay) {
      siblings.forEach((node) => (node.inert = true));
      const panel = panelRef.current;
      if (panel && !panel.contains(document.activeElement)) {
        // Focusing the maximize action opens its tooltip over the first row.
        const target = core
          ? panel
          : panel.querySelector<HTMLButtonElement>(
              '[role="tab"][aria-selected="true"], [data-chat-side-actions] button',
            );
        target?.focus({ preventScroll: true });
      }
    }
    // A popover can unmount before Escape reaches the window in the bubble phase.
    let escapeInPopup: KeyboardEvent | undefined;
    const capture = (event: KeyboardEvent) => {
      if (
        event.key === "Escape" &&
        document.querySelector('[role="dialog"],[role="listbox"],[role="menu"],[data-state="open"][aria-haspopup]')
      )
        escapeInPopup = event;
    };
    const handle = (event: KeyboardEvent) => {
      if (event === escapeInPopup || event.isComposing) return;
      if (
        event.defaultPrevented ||
        event.key !== "Escape" ||
        document.querySelector('[data-state="open"][role="menu"], [role="dialog"]')
      )
        return;
      const focused = document.activeElement;
      if (focused instanceof Element && focused !== document.body && !parent?.contains(focused)) return;
      if (
        compact &&
        focused instanceof Element &&
        focused.closest("input,textarea,[contenteditable=true],[aria-expanded=true][role=combobox]")
      )
        return;
      event.preventDefault();
      const up =
        compact && active?.kind === "files" && panelRef.current?.querySelector<HTMLButtonElement>("[data-room-back]");
      if (up) up.click();
      else if (maximized) setMaximized(false);
      else onCollapse();
    };
    if (compact) window.addEventListener("keydown", capture, true);
    window.addEventListener("keydown", handle);
    return () => {
      window.removeEventListener("keydown", capture, true);
      window.removeEventListener("keydown", handle);
      siblings.forEach((node) => (node.inert = false));
    };
  }, [visible, maximized, overlay, onCollapse, compact, core, active?.kind]);
  async function close(tab: ChatSideTab) {
    if (tab.kind === "browser" && tab.browserID) {
      setClosingBrowser(true);
      try {
        await closeBrowserSession(roomID, tab.browserID);
      } catch {
        setBrowserError(true);
        return;
      } finally {
        setClosingBrowser(false);
      }
    }
    if (compact) {
      patch((current) => {
        const next = closeChatSideTab(current, tab.id);
        if (current.activeID !== tab.id || (tab.kind === "file" && tab.originTabID)) return next;
        const remaining = next.tabs.filter((item) => !isScionPanel(item));
        const previous = next.tabs.find((item) => item.id === lastPanel.current);
        return {
          ...next,
          activeID:
            remaining.find((item) => item.id === next.activeID)?.id ??
            remaining.at(-1)?.id ??
            previous?.id ??
            next.activeID,
        };
      });
    } else closeTab(tab.id);
    if (tab.kind === "thread") onThreadClose?.();
    requestAnimationFrame(() =>
      panelRef.current
        ?.querySelector<HTMLButtonElement>('[role="tab"][aria-selected="true"], [data-chat-tool-picker] button')
        ?.focus({ preventScroll: true }),
    );
  }
  async function closeAll() {
    setClosingBrowser(true);
    try {
      await Promise.all(
        state.tabs
          .filter((tab) => tab.kind === "browser" && tab.browserID)
          .map((tab) => closeBrowserSession(roomID, (tab as Extract<ChatSideTab, { kind: "browser" }>).browserID!)),
      );
    } catch {
      setBrowserError(true);
      return;
    } finally {
      setClosingBrowser(false);
    }
    const hasThread = state.tabs.some((tab) => tab.kind === "thread");
    const kept = compact ? state.tabs.filter(isScionPanel) : [];
    patch({ tabs: kept, activeID: kept.find((tab) => tab.id === lastPanel.current)?.id ?? kept[0]?.id ?? "" });
    if (hasThread) onThreadClose?.();
  }
  function persistWidth(next: number) {
    setWidth(next);
    try {
      localStorage.setItem(CHAT_SIDE_PANEL_WIDTH_STORAGE_KEY, String(next));
    } catch {
      /* Width remains usable without storage. */
    }
  }
  function newTab(kind: ChatToolKind, previousID?: string) {
    const tab: ChatSideTab =
      kind === "browser" ? { id: previousID ?? createUUID(), kind, url: "" } : { id: kind, kind };
    if (previousID) replaceTab(tab, previousID);
    else openTab(tab);
  }
  const iconFor = (tab: ChatSideTab) =>
    tab.kind === "reviews"
      ? GitPullRequest
      : tab.kind === "new"
        ? LayoutGrid
        : tab.kind === "files"
          ? fileScope.scionRepository && !compact
            ? FolderGit2
            : Folder
          : tab.kind === "browser"
            ? Globe
            : tab.kind === "activity"
              ? Activity
              : tab.kind === "tasks"
                ? compact
                  ? CircleDot
                  : ListTodo
                : tab.kind === "thread"
                  ? MessageSquare
                  : tab.kind === "sources"
                    ? BookOpen
                    : documentPreviewKind({ name: tab.name, mediaType: tab.mediaType }) === "html"
                      ? Globe
                      : FileText;
  const labelFor = (tab: ChatSideTab) =>
    tab.kind === "reviews"
      ? t("scionReviews")
      : tab.id === SCION_PAGE_TAB_ID
        ? "Scion"
        : tab.kind === "new"
          ? t("chatSideNewTitle")
          : tab.kind === "files"
            ? t(fileScope.scionRepository ? "scionFiles" : "chatFiles")
            : tab.kind === "activity"
              ? t("conversationActivityOpen")
              : tab.kind === "tasks"
                ? t(fileScope.scionRepository ? "scionTasks" : "roomTasksOpen")
                : tab.kind === "thread"
                  ? t("threadPanelTitle")
                  : tab.kind === "sources"
                    ? t("citationDrawerTitle")
                    : tab.kind === "file"
                      ? tab.name
                      : tab.url
                        ? new URL(tab.url).hostname
                        : t("chatBrowser");
  const tabActions = (
    <div className={chatSidePanelStyles["chat-side-leading-actions"]}>
      <PanelTooltip content={t("chatSideNew")}>
        <Button
          iconOnly
          size="sm"
          variant="tertiaryGray"
          aria-label={t("chatSideNew")}
          onClick={() => openTab({ id: createUUID(), kind: "new" })}
        >
          <Plus size={compact ? 16 : 18} />
        </Button>
      </PanelTooltip>
      {(!compact || visibleTabs.length > 0) && (
        <PanelTooltip content={t("chatSideCloseAll")}>
          <Button
            iconOnly
            size="sm"
            variant="tertiaryGray"
            aria-label={t("chatSideCloseAll")}
            disabled={!state.tabs.length || closingBrowser}
            onClick={closeAll}
          >
            {compact ? <CopyX size={16} /> : <X size={17} />}
          </Button>
        </PanelTooltip>
      )}
    </div>
  );
  return (
    <aside
      ref={panelRef}
      tabIndex={core ? -1 : undefined}
      hidden={!visible}
      className={chatSidePanelStyles["chat-side-panel"]}
      data-chat-side-panel
      data-room-tools={compact || undefined}
      data-layout={maximized ? "maximized" : overlay ? "overlay" : "split"}
      data-resizing={resizing}
      style={{ "--chat-side-width": `${actualWidth}px` } as CSSProperties}
      aria-label={t("chatSidePanel")}
    >
      {!overlay && !maximized ? (
        <div
          className={chatSidePanelStyles["chat-side-resizer"]}
          role="separator"
          tabIndex={0}
          aria-label={t("chatSideResize")}
          aria-orientation="vertical"
          aria-valuemin={CHAT_SIDE_MIN_WIDTH}
          aria-valuemax={Math.max(CHAT_SIDE_MIN_WIDTH, containerWidth - CHAT_CONVERSATION_MIN_WIDTH)}
          aria-valuenow={actualWidth}
          onPointerDown={(event) => {
            if (event.button !== 0) return;
            autoCollapseArmed.current = true;
            drag.current = { pointerID: event.pointerId, x: event.clientX, width: actualWidth };
            event.currentTarget.setPointerCapture(event.pointerId);
            setResizing(true);
          }}
          onPointerMove={(event) => {
            if (drag.current?.pointerID === event.pointerId) {
              const next = clampChatSideWidth(drag.current.width + drag.current.x - event.clientX, containerWidth);
              setWidth(next);
              requestRoom(next);
            }
          }}
          onPointerUp={() => {
            drag.current = null;
            setResizing(false);
            persistWidth(actualWidth);
          }}
          onPointerCancel={() => {
            drag.current = null;
            setResizing(false);
          }}
          onKeyDown={(event) => {
            if (!["ArrowLeft", "ArrowRight", "Home"].includes(event.key)) return;
            event.preventDefault();
            const next = clampChatSideWidth(
              event.key === "Home" ? DEFAULT_PANEL_WIDTH : actualWidth + (event.key === "ArrowLeft" ? 24 : -24),
              containerWidth,
            );
            autoCollapseArmed.current = true;
            persistWidth(next);
            requestRoom(next);
          }}
        />
      ) : null}
      <header
        className={chatSidePanelStyles["chat-side-header"]}
        data-with-documents={(core && visibleTabs.length > 0) || undefined}
      >
        {!compact && tabActions}
        {core && <h2 className={chatSidePanelStyles.roomTitle}>{t(scionPanelLabels[active.kind])}</h2>}
        {core && <div className={chatSidePanelStyles.roomHeaderHost} ref={setHeaderHost} />}
        {(!compact || visibleTabs.length > 0) && (
          <div
            className={chatSidePanelStyles["chat-side-tabs"]}
            onKeyDown={(event) => {
              if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
              if (!visibleTabs.length) return;
              event.preventDefault();
              const index = Math.max(
                0,
                visibleTabs.findIndex((tab) => tab.id === state.activeID),
              );
              const next =
                event.key === "Home"
                  ? 0
                  : event.key === "End"
                    ? visibleTabs.length - 1
                    : (index + (event.key === "ArrowRight" ? 1 : -1) + visibleTabs.length) % visibleTabs.length;
              const tab = visibleTabs[next];
              if (tab) {
                patch({ activeID: tab.id });
                panelRef.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus();
              }
            }}
          >
            {/* Keep close buttons outside the accessible tab list. */}
            {visibleTabs.length > 0 && (
              <div
                className="absolute"
                role="tablist"
                aria-label={t("chatSideTabs")}
                aria-owns={visibleTabs.map((tab) => `chat-tab-label-${encodeURIComponent(tab.id)}`).join(" ")}
              />
            )}
            {visibleTabs.map((tab) => {
              const Icon = iconFor(tab);
              return (
                <div
                  className={chatSidePanelStyles["chat-side-tab"]}
                  data-active={tab.id === state.activeID}
                  key={tab.id}
                >
                  <PanelTooltip content={labelFor(tab)}>
                    <button
                      type="button"
                      role="tab"
                      aria-label={labelFor(tab)}
                      aria-selected={tab.id === state.activeID}
                      tabIndex={tab.id === state.activeID || (core && tab === visibleTabs[0]) ? 0 : -1}
                      id={`chat-tab-label-${encodeURIComponent(tab.id)}`}
                      aria-controls={`chat-tab-${encodeURIComponent(tab.id)}`}
                      onClick={() => patch({ activeID: tab.id })}
                    >
                      {tab.kind === "files" && !compact ? (
                        <span className={chatSidePanelStyles["chat-side-folder-icon"]} aria-hidden="true" />
                      ) : tab.kind === "file" ? (
                        <span className={chatSidePanelStyles["chat-side-file-icon"]} aria-hidden="true" />
                      ) : (
                        <Icon size={15} aria-hidden="true" />
                      )}
                      <span>{labelFor(tab)}</span>
                    </button>
                  </PanelTooltip>
                  <PanelTooltip content={t("chatCloseTab", { name: labelFor(tab) })}>
                    <Button
                      iconOnly
                      size="sm"
                      variant="tertiaryGray"
                      className={chatSidePanelStyles["chat-side-tab-close"]}
                      aria-label={t("chatCloseTab", { name: labelFor(tab) })}
                      disabled={closingBrowser}
                      onClick={() => close(tab)}
                    >
                      <X size={13} />
                    </Button>
                  </PanelTooltip>
                </div>
              );
            })}
          </div>
        )}
        {compact && tabActions}
        <div className={chatSidePanelStyles["chat-side-layout-actions"]} data-chat-side-actions>
          <PanelTooltip content={t(maximized ? "chatSideRestore" : "chatSideMaximize")}>
            <Button
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t(maximized ? "chatSideRestore" : "chatSideMaximize")}
              onClick={() => setMaximized((value) => !value)}
            >
              {maximized ? <Minimize2 size={17} /> : <Maximize2 size={17} />}
            </Button>
          </PanelTooltip>
          <PanelTooltip content={t("chatSideCollapse")}>
            <Button
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t("chatSideCollapse")}
              onClick={() => {
                setMaximized(false);
                onCollapse();
              }}
            >
              <SidebarChevronIcon direction="right" />
            </Button>
          </PanelTooltip>
        </div>
      </header>
      <div className={chatSidePanelStyles["chat-side-content"]}>
        {browserError ? (
          <div role="alert" className={chatSidePanelStyles["chat-side-status"]}>
            <span>{t("chatAgentBrowserFailed")}</span>
            <Button
              size="sm"
              variant="secondaryGray"
              onClick={() => {
                setBrowserError(false);
                void browsers.refetch();
              }}
            >
              {t("chatBrowserRetry")}
            </Button>
          </div>
        ) : null}
        {!state.tabs.length ? (
          <WelcomeTab t={t} onSelect={newTab} kinds={kinds} scion={!!fileScope.scionRepository} />
        ) : null}
        {state.tabs.map((tab) => (
          <TabBody
            key={
              tab.kind === "file" && tab.reference?.source === "workspace"
                ? JSON.stringify([tab.id, fileScope.workspaceAccess?.accountKey])
                : tab.id
            }
            host={compact && tab.id === state.activeID ? headerHost : null}
            tab={tab}
            active={tab.id === state.activeID && visible}
          >
            {tab.kind === "new" ? (
              <WelcomeTab
                t={t}
                onSelect={(kind) => newTab(kind, tab.id)}
                kinds={kinds}
                scion={!!fileScope.scionRepository}
              />
            ) : tab.kind === "reviews" ? (
              conversation?.scion_repository && (
                <ScionReviews
                  key={roomID}
                  room={conversation}
                  usersById={usersById}
                  currentUserID={fileScope.userID}
                  t={t}
                />
              )
            ) : tab.kind === "tasks" ? (
              roomTasksPanel
            ) : tab.kind === "files" && fileScope.scionRepository ? (
              <ScionFiles
                key={roomID}
                room={roomID}
                repo={fileScope.scionRepository}
                t={t}
                onReference={onScionFileReference}
              />
            ) : tab.kind === "files" ? (
              <FilesTab
                key={fileScope.roomID || JSON.stringify([fileScope.defaultAgentID, fileScope.workspaceDir])}
                scope={fileScope}
                controller={controller}
                onPreview={onPreview}
                onReference={onReference}
                t={t}
              />
            ) : tab.kind === "browser" ? (
              tab.browserID ? (
                <AgentBrowserTab
                  roomID={roomID}
                  initialToken={manualTokens.current.get(tab.browserID)}
                  onInitialTokenConsumed={() => manualTokens.current.delete(tab.browserID!)}
                  session={
                    browsers.data?.find((session) => session.id === tab.browserID) ?? {
                      id: tab.browserID,
                      room_id: roomID,
                      url: tab.url,
                      title: "",
                      revision: 0,
                      width: 1280,
                      height: 800,
                      can_go_back: false,
                      can_go_forward: false,
                      host: "server",
                    }
                  }
                  active={tab.id === state.activeID && visible}
                  t={t}
                />
              ) : (
                <BrowserTab
                  url={tab.url}
                  scionPage={tab.id === SCION_PAGE_TAB_ID}
                  active={tab.id === state.activeID && visible}
                  onNavigate={(url) => {
                    if (!getDesktopBridge() && tab.id !== SCION_PAGE_TAB_ID) void openManual(tab, url, true);
                    else replaceTab({ ...tab, url });
                  }}
                  onPopup={(url) => openTab({ id: createUUID(), kind: "browser", url })}
                  t={t}
                />
              )
            ) : tab.kind === "activity" ? (
              conversation ? (
                <ConversationActivityPanel
                  active={activityActive && tab.id === state.activeID && visible}
                  embedded
                  agents={agents}
                  conversation={conversation}
                  initialEntryID={tab.entryID}
                  actorSelection={usesCollaborationTranscript(conversation) ? tab : undefined}
                  locale={locale}
                  t={t}
                  usersById={usersById}
                  onClose={() => close(tab)}
                  onCitationSelect={onSources}
                />
              ) : null
            ) : tab.kind === "file" ? (
              <FileTab
                tab={tab}
                roomID={roomID}
                fileScope={fileScope}
                active={tab.id === state.activeID && visible}
                t={t}
                onClose={() => close(tab)}
                onReference={onReference}
                onPopup={(url) => openTab({ id: createUUID(), kind: "browser", url })}
              />
            ) : tab.kind === "thread" ? (
              (threadPanel ?? <div className={chatSidePanelStyles["chat-side-status"]}>{t("loading")}</div>)
            ) : (
              <SourcesTab
                tab={tab}
                roomID={roomID}
                active={tab.id === state.activeID && visible}
                content={conversation?.messages.find((m) => m.id === tab.messageID)?.content}
                t={t}
                onActiveChange={(id) => (id ? replaceTab({ ...tab, activeID: id }) : close(tab))}
              />
            )}
          </TabBody>
        ))}
      </div>
    </aside>
  );
}

function citationSourcesFromText(content: string | undefined) {
  return Array.from(parseCitationDocument(content ?? "").sources.values(), (source) => ({
    ...source,
    number: Number(source.id),
  }));
}

function SourcesTab({
  tab,
  roomID,
  active,
  content,
  t,
  onActiveChange,
}: {
  tab: Extract<ChatSideTab, { kind: "sources" }>;
  roomID: string;
  active: boolean;
  content?: string;
  t: TranslateFn;
  onActiveChange: (id: string | null) => void;
}) {
  const local = useMemo(() => tab.cited ?? citationSourcesFromText(content), [tab.cited, content]);
  const needsSource = !local.some((source) => source.id === tab.activeID);
  const query = useQuery({
    queryKey: ["room-citation", roomID, tab.messageID],
    enabled: active && needsSource && Boolean(tab.messageID),
    queryFn: async ({ signal }) => {
      const page = await fetchMessagePageRequest(roomID, { limit: 1, refreshIDs: [tab.messageID], signal });
      const message = [...page.messages, ...(page.refreshed ?? [])].find((m) => m.id === tab.messageID);
      return citationSourcesFromText(message?.content);
    },
  });
  const cited = needsSource ? query.data : local;
  if (!cited?.some((source) => source.id === tab.activeID)) {
    return (
      <div role="status" className={chatSidePanelStyles["chat-side-status"]}>
        {query.isError ? (
          <>
            <span>{t("sendNetworkError")}</span>
            <Button size="sm" onClick={() => void query.refetch()}>
              {t("retry")}
            </Button>
          </>
        ) : (
          t(query.isLoading ? "loading" : "citationSourceUnavailable")
        )}
      </div>
    );
  }
  return (
    <CitationSources variant="embedded" activeID={tab.activeID} cited={cited} t={t} onActiveChange={onActiveChange} />
  );
}

function WelcomeTab({
  t,
  onSelect,
  kinds,
  scion,
}: {
  t: TranslateFn;
  onSelect: (kind: ChatToolKind) => void;
  kinds: readonly ChatToolKind[];
  scion: boolean;
}) {
  const compact = Boolean(useContext(ScionContext) && scion);
  const tools = {
    files: {
      Icon: compact ? Folder : scion ? FolderGit2 : FolderIcon,
      label: scion ? "scionFiles" : "chatWorkspaceFiles",
      hint: scion ? "scionFilesHint" : "chatFilesHint",
    },
    browser: { Icon: Globe, label: "chatBrowser", hint: "chatBrowserEmpty" },
    activity: { Icon: Activity, label: "conversationActivityOpen", hint: "chatActivityHint" },
    tasks: {
      Icon: compact ? CircleDot : ListTodo,
      label: scion ? "scionTasks" : "roomTasksOpen",
      hint: scion ? "scionIssuesHint" : "roomTasksPanelHint",
    },
    reviews: { Icon: GitPullRequest, label: "scionReviews", hint: "scionReviewsHint" },
  };
  const priority: ChatToolKind[] = ["activity", "browser"];
  const ordered = compact ? priority.filter((kind) => kinds.includes(kind)) : kinds;
  return (
    <div className={chatSidePanelStyles["chat-side-welcome"]} data-chat-tool-picker>
      {ordered.map((kind) => {
        const { Icon, label, hint } = tools[kind];
        return (
          <button key={kind} data-tool-kind={kind} type="button" onClick={() => onSelect(kind)}>
            <span className={chatSidePanelStyles["chat-side-welcome-icon"]}>
              <Icon size={18} />
            </span>
            <span className={chatSidePanelStyles["chat-side-welcome-content"]}>
              <strong>{t(label)}</strong>
              <small>{t(hint)}</small>
            </span>
            {compact && <ChevronRight size={16} aria-hidden="true" />}
          </button>
        );
      })}
    </div>
  );
}

function TabBody({
  tab,
  active,
  children,
  host,
}: {
  host: HTMLElement | null;
  tab: ChatSideTab;
  active: boolean;
  children: ReactNode;
}) {
  const room = useContext(ScionContext);
  const core = room && isScionPanel(tab);
  const [visited, setVisited] = useState(active);
  useEffect(() => {
    if (active) setVisited(true);
  }, [active]);
  return (
    <div
      className={chatSidePanelStyles["chat-side-tab-body"]}
      role={core ? "region" : "tabpanel"}
      id={`chat-tab-${encodeURIComponent(tab.id)}`}
      aria-labelledby={`chat-tab-label-${encodeURIComponent(tab.id)}`}
      data-side-tab-id={tab.id}
      hidden={!active}
    >
      <RoomHeaderHost.Provider value={host}>{visited ? children : null}</RoomHeaderHost.Provider>
    </div>
  );
}

function FileTab({
  tab,
  roomID,
  fileScope,
  active,
  t,
  onClose,
  onReference,
  onPopup,
}: {
  tab: Extract<ChatSideTab, { kind: "file" }>;
  roomID: string;
  fileScope: ChatFileScope;
  active: boolean;
  t: TranslateFn;
  onClose: () => void;
  onReference: ReferenceFile;
  onPopup: (url: string) => void;
}) {
  const reader = useRoomFileReader(fileScope);
  const attachmentID = tab.reference?.source === "attachment" ? tab.reference.attachment_id : "";
  const needsCapability = Boolean(attachmentID && !reader.desktop && !tab.draft);
  const known = useMemo(
    () =>
      transcriptRoomFiles([...(fileScope.messages ?? []), ...(fileScope.retainedMessages ?? [])]).find(
        (file) => file.id === attachmentID,
      ),
    [fileScope.messages, fileScope.retainedMessages, attachmentID],
  );
  const attachment = useQuery({
    queryKey: ["chat-file-preview-source", roomID, attachmentID],
    queryFn: () => reader.resolve(attachmentID),
    enabled: needsCapability && !known,
    retry: false,
  });
  const resolved = known ?? attachment.data;
  const candidate = useMemo(() => {
    if (tab.draft) return tab.draft;
    if (!tab.reference) return undefined;
    if (needsCapability && (!resolved || !attachmentCapability(resolved))) return undefined;
    return filePreviewItem(
      roomID,
      tab.reference,
      tab.sizeBytes,
      tab.mediaType,
      resolved ? attachmentCapability(resolved) : "",
      fileScope.workspaceDir,
    );
  }, [tab, roomID, needsCapability, resolved, fileScope.workspaceDir]);
  const [current, setCurrent] = useState(candidate);
  useEffect(() => {
    setCurrent((previous) =>
      previous?.id === candidate?.id &&
      previous?.previewURL === candidate?.previewURL &&
      previous?.downloadURL === candidate?.downloadURL &&
      previous?.name === candidate?.name &&
      previous?.mediaType === candidate?.mediaType &&
      previous?.sizeBytes === candidate?.sizeBytes &&
      previous?.file === candidate?.file
        ? previous
        : candidate,
    );
  }, [candidate]);
  return current ? (
    <FilePreview
      item={current}
      sourceKey={JSON.stringify([
        roomID,
        fileScope.workspaceDir ?? "",
        fileScope.workspaceAccess?.accountKey,
        current.id,
      ])}
      onPopup={onPopup}
      active={active}
      t={t}
      onClose={onClose}
      toolbarAccessory={
        tab.reference ? (
          <WorkspacePathActions
            roomID={roomID}
            accountKey={fileScope.workspaceAccess?.accountKey}
            workspaceDir={fileScope.workspaceDir}
            reference={tab.reference}
            token={resolved ? attachmentCapability(resolved) : ""}
            active={active}
            t={t}
          />
        ) : undefined
      }
      onReference={tab.reference ? () => onReference(tab.reference!) : undefined}
    />
  ) : attachment.isLoading ? (
    <div className={chatSidePanelStyles["chat-side-status"]}>{t("loading")}</div>
  ) : (
    <div className={chatSidePanelStyles["chat-side-status"]} role="alert">
      {t("attachmentPreviewFailed")}
      <Button onClick={() => void attachment.refetch()}>{t("retry")}</Button>
    </div>
  );
}
