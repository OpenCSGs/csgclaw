import type { ScionIssue } from "@/api/scionRooms";
import { ScionIssueDetail } from "@/components/business/ConversationWorkspace/RoomTaskPanel";
import { scionURL } from "@/models/scion";
import { useRoomSettings } from "./useRoomSettings";
import { samplePDF } from "./samplePDF";
import {
  WorkspaceControllerContext,
  type WorkspaceController,
} from "@/hooks/workspace/workspaceControllerContextValue";
import { TooltipProvider, GlobalNoticeProvider } from "@/components/ui";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentProps } from "react";
import { MemoryRouter, Routes, Route } from "react-router-dom";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CircleCheck, GitCommitHorizontal, Maximize2, RefreshCw, FileUp } from "lucide-react";
import { QuoteIcon } from "@/components/business/Icons";
import { TaskWorkspaceSidebar } from "@/pages/WorkspacePage/components/TaskWorkspaceSidebar";
import { WorkspaceMainPanel } from "@/pages/WorkspacePage/components/WorkspaceMainPanel";
import { ConversationPane } from "@/components/business/ConversationWorkspace";
import { useChatSidePanel } from "@/components/business/ChatSidePanel";
import { ScionContext, type Target } from "@/components/business/ScionContext";
import { Button } from "@/components/ui";
import { createTranslator } from "@/shared/i18n";
import { useScionReferencePicker } from "@/hooks/workspace/useScionReferencePicker";
import { type IMMessage } from "@/models/conversations";
import {
  attachmentSelectionError,
  createAttachmentDrafts,
  selectAttachmentFiles,
  type AttachmentDraft,
} from "@/models/attachments";
import {
  parseComposerSegments,
  segmentsToPlainText,
  serializeComposerSegments,
  placeCaretAtEnd,
  insertComposerSegmentsAtSelection,
  type ComposerSegment,
} from "@/models/composer";
import {
  initial,
  issues,
  repo,
  roomID,
  chart,
  chartName,
  files,
  message,
  reference,
  install,
  params,
  deliver,
  revisions,
} from "./data";
import styles from "./ScionRoom.module.css";
install();
const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
const noop = () => {};

const scenario = params.get("case");
const batch = new Map<string, File[]>();
const urls = new Map<string, string>();
const wait = () => new Promise((resolve) => setTimeout(resolve, 750));
const chartTarget = { path: chartName, branch: "main", revision: [...revisions.keys()][0] };
function Submission({
  id,
  showFiles,
  t,
}: {
  id: string;
  showFiles: () => void;
  t: ReturnType<typeof createTranslator>;
}) {
  const [state, set] = useState("");
  const busy = state === "busy";
  const done = state.length > 8;
  const submit = async () => {
    if (busy || done) return;
    set("busy");
    await wait();
    if (!state && ["submit", "offline", "auth"].includes(scenario || "")) {
      set("error");
      return;
    }
    const sha = deliver(batch.get(id) ?? []);
    await client.invalidateQueries({ queryKey: ["scion-refs", roomID] });
    set(sha);
  };
  return (
    <div className={styles.submit}>
      {state === "error" && (
        <span role="alert">
          {t(scenario === "auth" ? "scionExpired" : scenario === "offline" ? "scionNoConnection" : "scionSubmitFailed")}
        </span>
      )}
      {done ? (
        <>
          <span role="status">
            <CircleCheck size={15} />
            {t("scionSubmitted")} · main · {state.slice(0, 7)}
          </span>
          <Button variant="linkColor" size="sm" onClick={showFiles}>
            {t("scionViewFiles")}
          </Button>
        </>
      ) : (
        <>
          <span title={repo}>
            <GitCommitHorizontal size={15} />
            monthly-reports / main
          </span>
          <Button variant="secondaryGray" size="sm" loading={busy} onClick={() => void submit()}>
            {state === "error" ? <RefreshCw size={14} /> : <FileUp size={14} />}
            {t(busy ? "scionSubmitting" : state === "error" ? "retry" : "scionSubmit")}
          </Button>
        </>
      )}
    </div>
  );
}
export function ScionRoom() {
  return (
    <QueryClientProvider client={client}>
      <GlobalNoticeProvider>
        <TooltipProvider>
          <MemoryRouter>
            <RoomView />
          </MemoryRouter>
        </TooltipProvider>
      </GlobalNoticeProvider>
    </QueryClientProvider>
  );
}
function RoomView() {
  const [locale, setLocale] = useState(params.get("lang") === "en" ? "en" : "zh");
  const [theme, setTheme] = useState<"light" | "dark">(params.get("theme") === "dark" ? "dark" : "light");
  const [collapsed, collapse] = useState(window.innerWidth < 1470);
  const t = useMemo(() => createTranslator(locale), [locale]);
  const [messages, setMessages] = useState(initial);
  const [draft, setDraft] = useState<ComposerSegment[]>([]);
  const [attachments, setFiles] = useState<AttachmentDraft[]>(() =>
    ["submit", "upload", "auth", "offline"].includes(scenario || "") ? createAttachmentDrafts([samplePDF()]) : [],
  );
  const [progress, setProgress] = useState(0);
  const [selectionError, setSelectionError] = useState("");
  const uploadID = useRef(0);
  const [status, setStatus] = useState<"idle" | "sending" | "failed">("idle");
  const [error, setError] = useState("");
  const [tools, setTools] = useState(false);
  const [calls, setCalls] = useState(false);
  const [settings, setSettings] = useState(params.get("view") === "settings");
  const { panel, settings: room, usersById, taskEntry } = useRoomSettings(t, () => setSettings(false));
  const users = panel.members;
  const [members, setMembers] = useState(false);
  const channelTools = useRef<HTMLDivElement>(null);
  const memberMenu = useRef<HTMLDivElement>(null);
  const editor = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLElement>(null);
  const last = useRef<Range | null>(null);
  const failUpload = useRef(scenario === "upload");
  const busy = useRef(false);
  const side = useChatSidePanel("sean", roomID);
  const { patch } = side;
  useLayoutEffect(() => {
    document.title = "第四季度费用复核 · CSGClaw UI Lab #426";
    const view = params.get("view");
    patch({
      open: window.innerWidth > 900 || view === "files" || view === "reviews",
      activeID: view === "files" || view === "reviews" ? view : "tasks",
      activePanel: "tools",
      tabs: [
        { id: "tasks", kind: "tasks" },
        { id: "files", kind: "files" },
        { id: "reviews", kind: "reviews" },
      ],
    });
    const resize = () => {
      if (window.innerWidth < 1470) collapse(true);
    };
    const remember = () => {
      const sel = getSelection();
      if (sel?.rangeCount && editor.current?.contains(sel.getRangeAt(0).commonAncestorContainer))
        last.current = sel.getRangeAt(0).cloneRange();
    };
    document.addEventListener("selectionchange", remember);
    window.addEventListener("resize", resize);
    return () => {
      document.removeEventListener("selectionchange", remember);
      window.removeEventListener("resize", resize);
      urls.forEach((u) => URL.revokeObjectURL(u));
    };
  }, [patch]);
  useLayoutEffect(() => {
    document.documentElement.dataset.theme = theme;
    document.documentElement.lang = locale;
  }, [theme, locale]);
  useEffect(() => {
    requestAnimationFrame(() => {
      const el = list.current;
      if (!el) return;
      const image = el.querySelector("figure");
      if (messages.length > initial.length || !image) el.scrollTop = el.scrollHeight;
      else
        el.scrollTop = Math.max(
          0,
          el.scrollTop + image.getBoundingClientRect().top - el.getBoundingClientRect().top - 110,
        );
    });
  }, [messages]);
  const sync = () => {
    setDraft(parseComposerSegments(editor.current));
    picker.sync();
  };
  const picker = useScionReferencePicker({ roomID, roomRepository: repo, editorRef: editor, t, onSync: sync });
  function selected(target: Target) {
    const r = reference(target);
    return draft.some(
      (d) =>
        d.type === "scion-reference" &&
        d.objectType === r.objectType &&
        d.objectID === r.objectID &&
        d.revision === r.revision,
    );
  }
  function cite(target: Target) {
    if (selected(target) || busy.current) return;
    if (document.querySelector('[data-chat-side-panel]:is([data-layout="overlay"],[data-layout="maximized"])'))
      patch({ open: false });
    const range = last.current;
    requestAnimationFrame(() => {
      const el = editor.current;
      if (!el) return;
      el.focus();
      if (range && el.contains(range.commonAncestorContainer)) {
        const sel = getSelection();
        sel?.removeAllRanges();
        sel?.addRange(range);
      } else placeCaretAtEnd(el);
      insertComposerSegmentsAtSelection([reference(target), { type: "text", text: " " }]);
      sync();
    });
  }
  function receipt(m: IMMessage) {
    if (m.id === initial[1].id)
      return (
        <figure className={styles.figure}>
          <button
            type="button"
            aria-label={t("previewAttachmentNamed", { name: chartName })}
            onClick={() => {
              const file = files.get(chartName)!;
              side.openTab({
                id: "file:chart",
                kind: "file",
                name: chartName,
                mediaType: file.type,
                sizeBytes: file.size,
                draft: { file, id: chartName, mediaType: file.type, name: chartName, sizeBytes: file.size },
              });
            }}
          >
            <img src={chart} alt={chartName} />
            <Maximize2 size={16} />
          </button>
          <figcaption>
            <span>{chartName}</span>
            <Button variant="linkColor" size="sm" disabled={selected(chartTarget)} onClick={() => cite(chartTarget)}>
              <QuoteIcon size={14} />
              {t(selected(chartTarget) ? "scionInDraft" : "scionCite")}
            </Button>
          </figcaption>
        </figure>
      );
    if (m.id && batch.has(m.id))
      return (
        <Submission
          id={m.id}
          t={t}
          showFiles={() => {
            side.closeTab("files");
            side.openTab({ id: "files", kind: "files" });
          }}
        />
      );
    return null;
  }
  async function send() {
    if (busy.current || (!attachments.length && !segmentsToPlainText(draft).trim())) return;
    busy.current = true;
    setStatus("sending");
    setError("");
    setSelectionError("");
    setProgress(0);
    const id = ++uploadID.current;
    for (const percent of attachments.length ? [18, 48, 81, 100] : [100]) {
      await new Promise((resolve) => setTimeout(resolve, 200));
      if (id !== uploadID.current) return;
      setProgress(percent);
    }
    busy.current = false;
    if (attachments.length && failUpload.current) {
      failUpload.current = false;
      setStatus("failed");
      setError(t("scionUploadFailed"));
      return;
    }
    const m = message("sean", serializeComposerSegments(draft));
    if (attachments.length) {
      batch.set(
        m.id!,
        attachments.map((a) => a.file),
      );
      m.attachments = attachments.map((a) => {
        const url = URL.createObjectURL(a.file);
        urls.set(a.id, url);
        return {
          created_at: m.created_at!,
          id: a.id,
          kind: a.kind,
          media_type: a.mediaType,
          name: a.name,
          download_url: url,
          preview_url: url,
          sha256: "",
          size_bytes: a.sizeBytes,
        };
      });
    }
    setMessages((prev) => [...prev, m]);
    setStatus("idle");
    setFiles([]);
    setDraft([]);
    last.current = null;
    picker.clear();
  }
  const [linked, setLinked] = useState<{ issue: ScionIssue; trigger: HTMLElement }>();
  function openIssue(issue: ScionIssue, trigger: HTMLElement) {
    setSettings(false);
    setLinked({ issue, trigger });
  }
  function followReference(event: React.MouseEvent) {
    const link = event.target instanceof Element ? event.target.closest("a") : null;
    if (!link || !link.href.startsWith(scionURL(repo) + "/") || !link.classList.contains("message-scion-reference"))
      return;
    const route = link.href.slice(scionURL(repo).length + 1);
    const [kind, id, ...parts] = route.split("/");
    if (kind === "issues") {
      const issue = issues.find((i) => i.number === Number(id));
      if (issue) {
        event.preventDefault();
        openIssue(issue, link);
      }
    } else if (kind === "blob") {
      const file = revisions.get(id)?.get(parts.map(decodeURIComponent).join("/"));
      if (!file) return;
      event.preventDefault();
      setSettings(false);
      side.openTab({
        id: route,
        kind: "file",
        name: file.name,
        mediaType: file.type,
        sizeBytes: file.size,
        draft: { file, id: route, name: file.name, mediaType: file.type, sizeBytes: file.size },
      });
    }
  }
  const sideProps = {
    entry: { isWorking: () => false, patch: noop, remove: noop },
    t,
    isSidebarCollapsed: collapsed,
    onCollapseSidebar: () => collapse(true),
    onExpandSidebar: () => collapse(false),
    currentUserID: "sean",
    usersById,
    activePane: { type: "conversation", id: roomID },
    workerAgentItems: [],
    agentItems: [],
    authStatus: { authenticated: true },
    theme,
    locale,
    onThemeChange: setTheme,
    onLocaleChange: setLocale,
    onSelectConversation: () => editor.current?.focus(),
    onOpenSettings: noop,
  } as unknown as ComponentProps<typeof TaskWorkspaceSidebar>;
  return (
    <ScionContext.Provider
      value={{
        cite,
        selected,
        binary: (path, revision) => revisions.get(revision)?.get(path),
        receipt,
        openIssue,
        detail: linked && (
          <ScionIssueDetail
            key={linked.issue.number}
            room={roomID}
            repository={repo}
            trigger={linked.trigger}
            issue={linked.issue}
            agents={users.filter((user) => user.role === "agent")}
            canComment={!room.archived}
            url={scionURL(repo)}
            t={t}
            onClose={() => setLinked(undefined)}
          />
        ),
      }}
    >
      <div className={styles.shell} data-collapsed={collapsed} onClickCapture={followReference}>
        <div className={styles.rail}>
          <TaskWorkspaceSidebar {...sideProps} />
        </div>
        <WorkspaceControllerContext.Provider
          value={{ t, sidebarProps: sideProps, ready: false, taskEntry } as unknown as WorkspaceController}
        >
          <Routes>
            <Route element={<WorkspaceMainPanel />}>
              <Route
                path="*"
                element={
                  <ConversationPane
                    conversation={{ ...room, messages }}
                    visibleMessages={messages}
                    conversationMembers={users}
                    usersById={usersById}
                    currentUserID="sean"
                    locale={locale}
                    theme={theme}
                    t={t}
                    authBusyProvider=""
                    authStatuses={{}}
                    channelToolsRef={channelTools}
                    memberMenuRef={memberMenu}
                    messageListRef={list}
                    editorRef={editor}
                    draftSegments={draft}
                    draftText={segmentsToPlainText(draft)}
                    attachmentDrafts={attachments}
                    composerError={selectionError}
                    sendProgress={progress}
                    onStopSend={() => {
                      uploadID.current++;
                      busy.current = false;
                      setProgress(0);
                      setStatus("idle");
                    }}
                    sendError={error}
                    sendStatus={status}
                    onAddAttachments={(incoming) => {
                      const result = selectAttachmentFiles(incoming, attachments);
                      setSelectionError(attachmentSelectionError(result, t));
                      setFiles([...attachments, ...createAttachmentDrafts(result.files)]);
                      setStatus("idle");
                      setError("");
                    }}
                    onRemoveAttachment={(id) => {
                      setFiles((a) => a.filter((f) => f.id !== id));
                      setSelectionError("");
                      setStatus("idle");
                      setError("");
                    }}
                    onRetrySend={send}
                    onSendMessage={send}
                    onSyncComposer={sync}
                    scionReferencePicker={picker.props}
                    onComposerKeyDown={(e, block) => {
                      if (e.nativeEvent.isComposing || picker.onKeyDown(e)) return;
                      if (e.key === "Enter" && !e.shiftKey && !block) {
                        e.preventDefault();
                        void send();
                      }
                    }}
                    onComposerCompositionEnd={sync}
                    onComposerCompositionStart={noop}
                    onClearDraft={() => {
                      setDraft([]);
                      setFiles([]);
                      setError("");
                      setSelectionError("");
                      setStatus("idle");
                      picker.clear();
                    }}
                    inviteActionLabel={t("invite")}
                    mentionCandidates={[]}
                    mentionIndex={0}
                    mentionableUsersByName={new Map()}
                    messageActionBusy=""
                    messageActionFeedback={{}}
                    onApplyMention={noop}
                    onCloseThread={noop}
                    onDeleteRoom={noop}
                    onInviteAction={() => setSettings(true)}
                    memberPanelProps={settings ? panel : undefined}
                    onMessageAction={(action, m) => {
                      if (action.id === "copy" && m) void navigator.clipboard.writeText(String(m.content || ""));
                    }}
                    onOpenThread={noop}
                    onPreviewUser={noop}
                    onProviderLogin={noop}
                    onSendThreadReply={noop}
                    onThreadDraftChange={noop}
                    onToggleChannelTools={setTools}
                    onToggleMemberList={setMembers}
                    onToggleToolCalls={setCalls}
                    selectedMessageCount={0}
                    showChannelTools={tools}
                    showMemberList={members}
                    showToolCalls={calls}
                    threadDraftSegments={[]}
                    threadError=""
                    threadLoading={false}
                  />
                }
              />
            </Route>
          </Routes>
        </WorkspaceControllerContext.Provider>
      </div>
    </ScionContext.Provider>
  );
}
