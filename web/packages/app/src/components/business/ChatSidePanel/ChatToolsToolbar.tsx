import chatSidePanelStyles from "./ChatSidePanel.module.css";
import { createUUID } from "@/shared/lib/uuid";
import type { RefObject } from "react";
import { ScionMenu } from "./ScionMenu";
import { Activity, FolderGit2, Globe, ListTodo, Workflow } from "lucide-react";
import { FolderIcon } from "@/components/business/FileTypeIcon";
import { Button, Tooltip } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import type { useChatSidePanel } from "./useChatSidePanel";
import { SCION_PAGE_TAB_ID } from "@/models/chatSidePanel";
import { isDesktopRuntime } from "@/shared/platform/runtime";

export function ChatToolsToolbar({
  controller,
  onActivity,
  hasRoomTasks,
  scionRepository,
  onOpenTool,
  suspended = false,
  triggerRef,
  t,
}: {
  controller: ReturnType<typeof useChatSidePanel>;
  onActivity: () => void;
  hasRoomTasks?: boolean;
  scionRepository?: string;
  onOpenTool?: () => void;
  suspended?: boolean;
  triggerRef: RefObject<HTMLElement | null>;
  t: TranslateFn;
}) {
  const actions = [
    ...(hasRoomTasks
      ? [
          {
            id: "tasks",
            label: t(scionRepository ? "scionTasks" : "roomTasksOpen"),
            icon: scionRepository ? Workflow : ListTodo,
            action: () => controller.openTab({ id: "tasks", kind: "tasks" }),
          },
        ]
      : []),
    { id: "activity", label: t("conversationActivityOpen"), icon: Activity, action: onActivity },
    {
      id: "files",
      label: t(scionRepository ? "scionFiles" : "chatFiles"),
      icon: scionRepository ? FolderGit2 : FolderIcon,
      action: () => controller.openTab({ id: "files", kind: "files" }),
    },
    {
      id: "browser",
      label: t("chatBrowser"),
      icon: Globe,
      action: () => {
        const browser = controller.state.tabs.find((tab) => tab.kind === "browser" && tab.id !== SCION_PAGE_TAB_ID);
        if (browser) controller.patch({ open: true, activeID: browser.id });
        else controller.openTab({ id: createUUID(), kind: "browser", url: "" });
      },
    },
  ];
  const activeTab = controller.state.tabs.find((tab) => tab.id === controller.state.activeID);
  return (
    <div className={chatSidePanelStyles["chat-tools-actions"]} data-chat-tools>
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
