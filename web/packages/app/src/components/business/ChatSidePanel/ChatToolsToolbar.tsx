import chatSidePanelStyles from "./ChatSidePanel.module.css";
import { createUUID } from "@/shared/lib/uuid";
import type { RefObject } from "react";
import { ComputerUseDialog } from "./ComputerUseDialog";
import { WorkspaceLinkActions } from "./WorkspaceLinkActions";
import type { ChatFileScope } from "./types";
import { ScionMenu } from "./ScionMenu";
import { Activity, FolderGit2, GitPullRequest, Globe, ListTodo } from "lucide-react";
import { FolderIcon } from "@/components/business/FileTypeIcon";
import { Button, Tooltip } from "@/components/ui";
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
  scionRepository?: string;
  onOpenTool?: () => void;
  suspended?: boolean;
  triggerRef: RefObject<HTMLElement | null>;
  t: TranslateFn;
}) {
  const tasks = {
    id: "tasks",
    label: t(scionRepository ? "scionTasks" : "roomTasksOpen"),
    icon: ListTodo,
    action: () => controller.openTab({ id: "tasks", kind: "tasks" }),
  };
  const activity = { id: "activity", label: t("conversationActivityOpen"), icon: Activity, action: onActivity };
  const files = {
    id: "files",
    label: t(scionRepository ? "scionFiles" : "chatFiles"),
    icon: scionRepository ? FolderGit2 : FolderIcon,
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
    label: t("scionReviews"),
    icon: GitPullRequest,
    action: () => controller.openTab({ id: "reviews", kind: "reviews" }),
  };
  const actions = scionRepository
    ? [activity, browser, ...taskActions, reviews, files]
    : [...taskActions, activity, files, browser];
  const activeTab = controller.state.tabs.find((tab) => tab.id === controller.state.activeID);
  return (
    <div className={chatSidePanelStyles["chat-tools-actions"]} data-chat-tools>
      {fileScope?.defaultAgentID && fileScope.workspaceAccess?.allowed !== false && !suspended ? (
        <WorkspaceLinkActions key={`workspace:${fileScope.roomID}`} scope={fileScope} t={t} />
      ) : null}
      {actions.map(({ id, label, icon: Icon, action }) => {
        const active =
          !suspended && controller.state.open && activeTab?.kind === id && activeTab.id !== SCION_PAGE_TAB_ID;
        return (
          <Tooltip key={id} content={label} contentProps={{ side: "bottom" }}>
            <Button
              iconOnly
              size="lg"
              variant="secondaryGray"
              active={active}
              aria-label={label}
              aria-pressed={active}
              onClick={(event) => {
                triggerRef.current = event.currentTarget;
                onOpenTool?.();
                action();
              }}
            >
              <Icon size={19} />
            </Button>
          </Tooltip>
        );
      })}
      {roomID && !suspended ? <ComputerUseDialog key={`computer:${roomID}`} room={roomID} t={t} /> : null}
      {scionRepository && (
        <ScionMenu
          repo={scionRepository}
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
    </div>
  );
}
