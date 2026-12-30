import { useContext, useRef } from "react";
import { ScionContext } from "@/components/business/ScionContext";
import { DropdownMenuRoot, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem } from "@/components/ui";
import chatSidePanelStyles from "./ChatSidePanel.module.css";
import { createUUID } from "@/shared/lib/uuid";
import type { RefObject } from "react";
import { ComputerUseDialog } from "./ComputerUseDialog";
import { WorkspaceLinkActions } from "./WorkspaceLinkActions";
import type { ChatFileScope } from "./types";
import { scionPanelLabels } from "./scionPanels";
import { ScionMenu } from "./ScionMenu";
import { Activity, CircleDot, Ellipsis, Folder, FolderGit2, GitPullRequest, Globe, ListTodo } from "lucide-react";
import { FolderIcon } from "@/components/business/FileTypeIcon";
import { Button, IconButton, Tooltip } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import type { useChatSidePanel } from "./useChatSidePanel";
import { SCION_PAGE_TAB_ID } from "@/models/chatSidePanel";
import { isDesktopRuntime } from "@/shared/platform/runtime";

export function ChatToolsToolbar({
  controller,
  roomID,
  fileScope,
  onActivity,
  hasRoomTasks,
  scionGroup,
  scionRepository,
  onOpenTool,
  suspended = false,
  triggerRef,
  t,
}: {
  fileScope?: ChatFileScope;
  controller: ReturnType<typeof useChatSidePanel>;
  roomID?: string;
  onActivity: () => void;
  hasRoomTasks?: boolean;
  scionGroup?: boolean;
  scionRepository?: string;
  onOpenTool?: () => void;
  suspended?: boolean;
  triggerRef: RefObject<HTMLElement | null>;
  t: TranslateFn;
}) {
  const scionActions = useContext(ScionContext);
  const compact = scionGroup || Boolean(scionActions && scionRepository);
  const tasks = {
    id: "tasks",
    shortcut: scionPanelLabels.tasks,
    label: t(scionRepository ? "scionTasks" : "roomTasksOpen"),
    icon: compact ? CircleDot : ListTodo,
    action: () => controller.openTab({ id: "tasks", kind: "tasks" }),
  };
  const activity = {
    id: "activity",
    label: t("conversationActivityOpen"),
    icon: Activity,
    action: onActivity,
  };
  const files = {
    id: "files",
    shortcut: scionPanelLabels.files,
    label: t(scionRepository ? "scionFiles" : "chatFiles"),
    icon: compact ? Folder : scionRepository ? FolderGit2 : FolderIcon,
    action: () => controller.openTab({ id: "files", kind: "files" }),
  };
  const browser = {
    id: "browser",
    label: t("chatBrowser"),
    icon: Globe,
    action: () => {
      const tab = controller.state.tabs.find((tab) => tab.kind === "browser" && tab.id !== SCION_PAGE_TAB_ID);
      if (tab) controller.patch({ open: true, activeID: tab.id });
      else controller.openTab({ id: createUUID(), kind: "browser", url: "" });
    },
  };
  const taskActions = hasRoomTasks ? [tasks] : [];
  const reviews = {
    id: "reviews",
    shortcut: scionPanelLabels.reviews,
    label: t("scionReviews"),
    icon: GitPullRequest,
    action: () => controller.openTab({ id: "reviews", kind: "reviews" }),
  };
  const actions = compact
    ? [...taskActions, files, ...(scionRepository ? [reviews] : [])]
    : scionRepository
      ? [activity, browser, ...taskActions, reviews, files]
      : [...taskActions, activity, files, browser];
  const moreButton = useRef<HTMLButtonElement | null>(null);
  const moreActions = [activity, browser];
  const { tabs, open, activeID } = controller.state;
  const activeTab = tabs.find((tab) => tab.id === activeID);
  const panelVisible = open && !suspended;
  return (
    <div className={chatSidePanelStyles["chat-tools-actions"]} data-chat-tools data-scion-compact={compact}>
      {fileScope?.defaultAgentID && fileScope.workspaceAccess?.allowed !== false && !suspended ? (
        <WorkspaceLinkActions key={`workspace:${fileScope.roomID}`} scope={fileScope} t={t} />
      ) : null}
      {actions.map((item) => {
        const { id, label, icon: Icon, action } = item;
        const active = panelVisible && activeTab?.kind === id && activeTab.id !== SCION_PAGE_TAB_ID;
        return (
          <Tooltip key={id} content={label} contentProps={{ side: "bottom" }}>
            <Button
              id={compact ? "chat-tab-label-" + id : undefined}
              aria-controls={compact && tabs.some((tab) => tab.id === id) ? "chat-tab-" + id : undefined}
              iconOnly={!compact}
              className={compact ? chatSidePanelStyles.shortcut : undefined}
              size={compact ? "sm" : "lg"}
              variant={compact ? "tertiaryGray" : "secondaryGray"}
              active={active}
              aria-label={label}
              aria-pressed={active}
              onClick={(event) => {
                triggerRef.current = event.currentTarget;
                if (compact && active) {
                  controller.patch({ open: false });
                  return;
                }
                onOpenTool?.();
                action();
              }}
            >
              <Icon size={compact ? 16 : 19} aria-hidden="true" />
              {compact && "shortcut" in item && (
                <span className={chatSidePanelStyles.shortcutLabel}>{t(item.shortcut)}</span>
              )}
            </Button>
          </Tooltip>
        );
      })}
      {scionRepository && (
        <ScionMenu
          repo={scionRepository}
          compact={compact}
          t={t}
          onOpenInPanel={
            isDesktopRuntime()
              ? (url) => {
                  onOpenTool?.();
                  controller.openTab({ id: SCION_PAGE_TAB_ID, kind: "browser", url });
                }
              : undefined
          }
        />
      )}
      {compact && (
        <span className={chatSidePanelStyles.moreTools}>
          <DropdownMenuRoot>
            <DropdownMenuTrigger asChild>
              <IconButton
                size="sm"
                variant="tertiaryGray"
                icon={<Ellipsis />}
                iconSize={16}
                label={t("scionMoreTools")}
                title={t("scionMoreTools")}
                ref={moreButton}
                active={
                  panelVisible &&
                  activeTab?.id !== SCION_PAGE_TAB_ID &&
                  moreActions.some((item) => item.id === activeTab?.kind)
                }
                className={chatSidePanelStyles.utility}
              />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" sideOffset={6} className={chatSidePanelStyles.moreMenu}>
              {moreActions.map(({ id, label, icon: Icon, action }) => (
                <DropdownMenuItem
                  key={id}
                  className={chatSidePanelStyles.scionLink}
                  onSelect={() => {
                    triggerRef.current = moreButton.current;
                    onOpenTool?.();
                    action();
                  }}
                >
                  <Icon size={16} />
                  {label}
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenuRoot>
        </span>
      )}
      {roomID && !suspended ? <ComputerUseDialog key={`computer:${roomID}`} room={roomID} t={t} /> : null}
    </div>
  );
}
