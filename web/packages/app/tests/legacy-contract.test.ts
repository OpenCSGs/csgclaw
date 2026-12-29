import { readdirSync, readFileSync, statSync } from "node:fs";
import { resolve } from "node:path";

function readTree(dir: string, pattern: RegExp): string {
  return readdirSync(dir)
    .flatMap((entry) => {
      const path = resolve(dir, entry);
      if (statSync(path).isDirectory()) {
        return readTree(path, pattern);
      }
      return pattern.test(entry) ? readFileSync(path, "utf8") : "";
    })
    .join("\n");
}

const source: string = readTree(resolve(process.cwd(), "src"), /\.(js|jsx|ts|tsx)$/);
const styles = readTree(resolve(process.cwd(), "src"), /\.css$/).replace(/:global\((\.[a-zA-Z][\w-]*)\)/g, "$1");

function styleRule(selector: string): string {
  const pattern = new RegExp(`${selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}\\s*\\{([^}]*)\\}`);
  return styles.match(pattern)?.[1] ?? "";
}

describe("legacy UI contract", () => {
  it("keeps the manager rebuild action card contract", () => {
    expect(source).toContain('const CSGCLAW_ACTION_CARD_TYPE = "csgclaw.action_card";');
    expect(source).toContain('const CSGCLAW_NOTIFY_CARD_TYPE = "csgclaw.notify_card";');
    expect(source).toContain("function ActionCard");
    expect(source).toContain("function isNotifyCardPayload");
    expect(source).toContain("function rebuildManagerFromBrowser");
    expect(source).not.toContain("function ManagerRebuildModal");
    expect(source).toContain("function createManagerAgentRequest");
    expect(source).toContain('post("api/v1/agents", payload)');
    expect(source).toContain('id: "u-manager",');
    expect(source).toContain("replace: true,");
    expect(source).toContain("const rebuiltAgent = await createManagerAgentRequest();");
    expect(source).not.toContain("payload.image = options.image;");
    expect(source).toContain("await refreshAgentsWithUpdatedAgent(rebuiltAgent);");
    expect(source).not.toContain('request("api/v1/agents/u-manager/recreate"');
    expect(source).not.toContain("saved.profile_complete");
    expect(source).not.toContain("if (saved.profile_complete)");
    expect(source).toContain('link.setAttribute("target", "_blank");');
    expect(source).toContain('link.setAttribute("rel", "noopener noreferrer");');
  });

  it("keeps hub template creation behavior", () => {
    expect(source).toContain("onCreateFromTemplate: openCreateAgentFromTemplate");
    expect(source).toContain("requiresOpenCSGAuthentication && !requireOpenCSGAuthentication()");
    expect(source).toContain('from_template: agentDraft.from_template || ""');
    expect(source).toContain('templateLabel: "模板"');
    expect(source).toContain("onClick={() => onCreateFromTemplate?.(selectedTemplate)}");
    expect(source).toContain("function localizeTemplateSourceTag(source, locale)");
    expect(source).toContain('if (value === "builtin")');
    expect(source).toContain('return "内建";');
    expect(source).toContain('if (value === "local")');
    expect(source).toContain('return "本地";');
    expect(source).toContain('if (value === "official")');
    expect(source).toContain('return "官方";');
    expect(source).toContain("localizeTemplateSourceTag(item.source?.name, locale)");
    expect(source).toContain("templateSourceLabelKey(selectedTemplate, templateUsername)");
    expect(source).toContain("function templateMatchesRuntime(template, runtimeKind)");
  });

  it("keeps channel-scoped participant and notification frontend contracts", () => {
    expect(source).toContain('get<AgentLike[]>("api/v1/agents?include_participants=true")');
    expect(source).toContain('post<ParticipantLike>("api/v1/channels/csgclaw/participants"');
    expect(source).toContain('"api/v1/channels/csgclaw/participants?type=notification"');
    expect(source).toContain("patchNotificationBotRequest");
    expect(source).toContain("createNotificationBotRequest");
    expect(source).toContain("deleteAgentLikeRequest(item)");
    expect(source).toContain("del(`api/v1/agents/${encodeURIComponent(agentID)}`)");
    expect(source).toContain('params.set("delete_agent", "if_unreferenced");');
    expect(source).toContain("const SHOW_AGENT_LIFECYCLE_ACTIONS = false;");
    expect(source).toContain('export const BOT_TYPE_NOTIFICATION = "notification"');
    expect(source).toContain("function NotifierControls");
    expect(source).toContain("function draftNotifierRuntimeOptionsForSave");
    expect(source).toContain("notifier_remote_subscription_id");
    expect(source).toContain("/api/v1/channels/csgclaw/participants/${encodeURIComponent(id)}/notifications");
  });

  it("keeps the agent publish action contract", () => {
    expect(source).toContain('agentSaveLocalTemplate: "Save as local template"');
    expect(source).toContain('agentPublishCommunity: "发布到社区"');
    expect(source).toContain("async function publishAgentPage(");
    expect(source).toContain("function publishAgentTemplateRequest");
    expect(source).toContain('const HUB_TEMPLATES_PATH = "/api/v1/hub/templates";');
    expect(source).toContain("post<HubTemplate>(HUB_TEMPLATES_PATH, payload)");
    expect(source).toContain("includeMemory,");
    expect(source).toContain('get("api/v1/agents/image-candidates")');
    expect(source).toContain("agent_id: agentID");
    expect(source).toContain("setSelectedHubTemplateId(published.id);");
    expect(source).toContain('className="agent-actions-menu"');
    expect(source).toContain('onSelect={() => onPublish?.("local")}');
    expect(source).toContain('onSelect={() => onPublish?.("official")}');
    expect(source).toContain("const canPublishLocal =");
    expect(source).toContain('runtimeKind === "dsh"');
    expect(source).toContain('runtimeKind === "dsh"');
    expect(source).toContain("canPublishCommunityTemplateRuntime(runtimeKind)");
  });

  it("keeps thread context hidden and shows the thread affordance as a message hover toolbar", () => {
    const messageActionControlsRule = styleRule(".message-action-controls");
    const messageHoverActionsRule = styleRule(".message-hover-actions");
    const threadMessageActionsRule = styleRule(".thread-message-actions");

    expect(source).toContain("message-hover-actions");
    expect(source).toContain("thread-hover-button");
    expect(source).toContain("data-message-id={message.id || undefined}");
    expect(source).toContain('data-tooltip={t("replyInThread")}');
    expect(source).toContain('threads: "threads"');
    expect(source).toContain("WorkspaceThreadRow");
    expect(source).toContain('threadsTab: "Threads"');
    expect(source).toContain('noThreads: "No threads yet."');
    expect(source).not.toContain('className="thread-strip"');
    expect(source).not.toContain('className="thread-context"');
    expect(source).not.toContain('t("threadContext")');
    expect(styles).toContain(".message-row:hover .message-hover-actions");
    expect(messageActionControlsRule).toContain("gap: 0 8px;");
    expect(messageHoverActionsRule).toContain("top: 100%;");
    expect(messageHoverActionsRule).toContain("left: 0;");
    expect(messageHoverActionsRule).toContain("padding-top: 8px;");
    expect(messageHoverActionsRule).toContain("pointer-events: auto;");
    expect(threadMessageActionsRule).toContain("top: 100%;");
    expect(threadMessageActionsRule).toContain("left: 0;");
    expect(threadMessageActionsRule).toContain("padding-top: var(--space-2);");
    expect(styles).toContain("--space-2: 8px;");
    expect(threadMessageActionsRule).toContain("pointer-events: none;");
    expect(styleRule(".thread-message-actions:hover")).toContain("pointer-events: auto;");
    expect(styles).toContain(".thread-message:focus-within .thread-message-actions");
    expect(styles).toContain(".message-hover-actions:hover");
    expect(styles).toContain(".thread-message-actions:hover");
    expect(styles).not.toMatch(
      /\.message-hover-actions > \.message-action-button,\s*\.thread-message-actions > \.message-action-button\s*\{[^}]*pointer-events:\s*none;/,
    );
    expect(styles).not.toContain("bottom: -15px");
    expect(styles).toContain("[data-tooltip]:hover::after");
    expect(source).toContain("message-thread-actions has-thread-summary");
    expect(source).toContain("const threadBodyRef = useRef<HTMLDivElement | null>(null);");
    expect(source).toContain("mentionableUsers={conversationMembers}");
    expect(styles).toContain(".thread-composer-box > .mention-picker");
  });

  it("keeps the message timeline from exposing horizontal scroll", () => {
    expect(styles).toMatch(/\.messages\s*\{[\s\S]*overflow-x:\s*hidden;/);
    expect(styles).toContain(".chat-panel.has-thread-panel > .conversation-message-area");
    expect(styles).toMatch(/\.chat-panel\.has-thread-panel > \.conversation-message-area[\s\S]*min-width:\s*0;/);
    expect(styles).toMatch(/\.message-row\s*\{[\s\S]*max-width:\s*min\(100%, 76%, 840px\);/);
  });

  it("uses one transient scrollbar contract across the app", () => {
    expect(styles).toContain("*::-webkit-scrollbar");
    expect(styles).toContain("width: 6px;");
    expect(styles).toContain("height: 6px;");
    expect(styles).toContain('*[data-scrollbar-active="true"]::-webkit-scrollbar-thumb');
    expect(styles).toContain("scrollbar-width: thin;");
    expect(source).toContain('document.addEventListener("scroll", handleScroll, true);');
    expect(source).toContain("const SCROLLBAR_HIDE_DELAY_MS = 700;");
  });

  it("keeps the full exec_command activity label visible", () => {
    const activityListRule = styleRule(".agent-activity-list");
    const activityRowRule = styleRule(".agent-activity-row-main");
    const activityBadgeRule = styleRule(".agent-activity-type-badge");

    expect(activityListRule).toContain("--agent-activity-type-column-width: 128px;");
    expect(activityRowRule).toContain("var(--agent-activity-type-column-width)");
    expect(activityBadgeRule).toContain("width: var(--agent-activity-type-column-width);");
    expect(activityBadgeRule).toContain("max-width: var(--agent-activity-type-column-width);");
    expect(styles).toMatch(
      /:root\[data-theme="dark"\] \.agent-activity-row:hover\s*\{[^}]*background:\s*color-mix\(in srgb, var\(--gray-800\) 72%, var\(--panel\)\);/,
    );
  });

  it("keeps the mention picker layered and compact", () => {
    expect(styles).toMatch(/\.mention-picker\s*\{[\s\S]*z-index:\s*var\(--z-portal-popover\);/);
    expect(styles).toMatch(/\.mention-picker\s*\{[\s\S]*bottom:\s*calc\(100% \+ 8px\);/);
    expect(styles).toMatch(/\.mention-option\s*\{[\s\S]*min-height:\s*56px;/);
  });

  it("keeps profile dialogs from clipping header or actions", () => {
    const dialog = readFileSync(
      resolve("src/pages/WorkspacePage/components/WorkspaceModals/AgentProfileModal.tsx"),
      "utf8",
    );
    const dialogStyles = readFileSync(resolve("../csgclaw-ui/src/components/Dialog/Dialog.module.css"), "utf8");
    expect(dialog).toMatch(/<DialogContent\s+scrollBody[\s\S]*<DialogHeader>[\s\S]*<DialogBody[\s\S]*<DialogFooter>/);
    expect(dialogStyles).toMatch(/\.csg-dialog-content\[data-scroll-body\]\s*\{[^}]*overflow:\s*hidden;/);
    expect(dialogStyles).toMatch(/> \.csg-dialog-body\s*\{[^}]*overflow:\s*auto;/);
    expect(dialogStyles).toMatch(/\.csg-dialog-header\s*\{[^}]*flex:\s*0 0 auto;/);
    expect(dialogStyles).toMatch(/\.csg-dialog-footer\s*\{[^}]*flex:\s*0 0 auto;/);
    expect(styles).not.toContain("top: -24px;");
  });

  it("keeps the team dialog on the shared scroll shell and bounds the member list", () => {
    const dialog = readFileSync(
      resolve("src/pages/WorkspacePage/components/WorkspaceModals/CreateTeamModal/CreateTeamModal.tsx"),
      "utf8",
    );
    const dialogStyles = readFileSync(
      resolve("src/pages/WorkspacePage/components/WorkspaceModals/CreateTeamModal/CreateTeamModal.module.css"),
      "utf8",
    );

    expect(dialog).toMatch(/<DialogContent\s+scrollBody\b[\s\S]*<DialogHeader>[\s\S]*<DialogBody[\s\S]*<DialogFooter>/);
    expect(dialog).toMatch(/<DialogBody[^>]*styles\.body[\s\S]*styles\.memberField/);
    expect(dialog).toContain("styles.compact");
    expect(dialog).toContain("styles.withError");
    expect(dialog).not.toContain("styles.dialog");
    expect(dialog).not.toContain("styles.header");
    expect(dialog).not.toContain("styles.footer");
    expect(dialogStyles).not.toMatch(/\.dialog\s*\{/);
    expect(dialogStyles).toMatch(/\.selection-list\s*\{[^}]*max-height:\s*min\(412px,\s*50dvh\);/);
    expect(dialogStyles).toMatch(/\.selection-list\s*\{[^}]*overflow-y:\s*auto;/);
    expect(dialogStyles).not.toMatch(/\.selection-list\s*\{[^}]*overscroll-behavior(?:-[xy])?:\s*contain;/);
    expect(dialogStyles).toMatch(/\.selection-list\s*\{[^}]*scrollbar-gutter:\s*stable;/);
    expect(dialogStyles).toMatch(/\.selection-list\s*\{[^}]*user-select:\s*none;/);
    expect(dialogStyles).toMatch(/\.selection-list\s*\{[^}]*-webkit-user-select:\s*none;/);
    expect(dialogStyles).toMatch(/\.body\s*\{[^}]*grid-template-rows:\s*auto auto minmax\(150px, 1fr\);/);
    expect(dialogStyles).toMatch(/\.body\.compact\s*\{[^}]*grid-template-rows:\s*auto auto auto;/);
    expect(dialogStyles).toMatch(
      /\.body\.withError\s*\{[^}]*grid-template-rows:\s*auto auto minmax\(150px, 1fr\) auto;/,
    );
    expect(dialogStyles).toMatch(/\.body\.compact\.withError\s*\{[^}]*grid-template-rows:\s*auto auto auto auto;/);
    expect(dialogStyles).toMatch(/\.submitError\s*\{[^}]*--csgclaw-ui-inline-error-margin-top:\s*0px;/);
    expect(dialogStyles).toMatch(/\.selection-item\s*\{[^}]*box-shadow:\s*var\(--shadow-xs\);/);
    expect(dialogStyles).toContain("rgba(77, 106, 214, 0.62)");
    expect(dialogStyles).toContain("rgba(77, 106, 214, 0.18)");
    expect(dialogStyles).toContain("#d0d5dd");
    expect(dialogStyles).not.toMatch(/\.body\s*\{[^}]*overscroll-behavior(?:-[xy])?:\s*contain;/);
    expect(dialogStyles).not.toMatch(/\.body\s*\{[^}]*overflow(?:-[xy])?:\s*auto;/);
    expect(dialogStyles).toMatch(/\.body > \[data-csg-field\]\s*\{[^}]*margin-top:\s*0;/);
    expect(dialogStyles).toMatch(/\.memberField\s*\{[^}]*grid-template-rows:\s*auto minmax\(0, 1fr\);/);
    expect(dialogStyles).toMatch(/\.memberField\s*\{[^}]*min-height:\s*0;/);
    expect(dialogStyles).not.toMatch(/\.memberField\s*\{[^}]*margin-top:/);
  });

  it("keeps the model provider page scrollable inside the fixed workspace panel", () => {
    const panelRule = styleRule(".chat-panel:has(> .model-provider-page)");
    const pageRule = styleRule(".model-provider-page");

    expect(panelRule).toContain("grid-template-rows: minmax(0, 1fr);");
    expect(pageRule).toContain("height: auto;");
    expect(pageRule).toContain("min-height: 100%;");
    expect(pageRule).toContain("overflow-x: hidden;");
    expect(pageRule).toContain("overflow-y: auto;");
  });

  it("shows agent running status dots in direct message rows", () => {
    expect(source).toContain(
      "const directAgent = isDirect && displayUser ? resolveAgentForUser(agents, displayUser) : null;",
    );
    expect(source).toContain("className={classNames(styles.statusDot, directAgentRunning && styles.online)}");
    expect(source).toMatch(/visibleDirectMessages\.map[\s\S]*agents=\{agentItems\}/);
    expect(source).toContain(
      "const messageAgent = relay ? undefined : resolveMessageAgent(agents, user, message.sender_id);",
    );
    expect(source).toContain("return resolveAgentForUser(agents, user, alternateUser ? [alternateUser] : []);");
    expect(source).toContain('className={`message-avatar-status ${messageAgentRunning ? "online" : ""}`}');
    expect(source).toContain("agents: agent.agentItems,");
    expect(styles).toContain(".message-avatar-status.online");
  });
});
