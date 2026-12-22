import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { TranslateFn } from "@/models/conversations";
import { linkedWorkspacePath } from "@/models/fileReferences";
import type { ChatFileScope } from "./types";
import { WorkspacePathActions } from "./WorkspacePathActions";

type LinkMenu = { agentID: string; path: string; left: number; top: number; source: HTMLAnchorElement };

export function WorkspaceLinkActions({ scope, t }: { scope: ChatFileScope; t: TranslateFn }) {
  const marker = useRef<HTMLSpanElement>(null);
  const [menu, setMenu] = useState<LinkMenu | null>(null);
  useEffect(() => {
    const panel = marker.current?.closest<HTMLElement>(".chat-panel");
    if (!panel) return;
    function select(event: MouseEvent) {
      const link =
        event.target instanceof Element ? event.target.closest<HTMLAnchorElement>(".message-content a[href]") : null;
      if (!link || link.closest(".chat-panel") !== panel) return;
      const path = linkedWorkspacePath(link.getAttribute("href") ?? "");
      if (!path) return;
      event.preventDefault();
      event.stopPropagation();
      const agentID =
        scope.direct === false
          ? link.closest<HTMLElement>("[data-message-id]")?.dataset.fileAgentId
          : scope.defaultAgentID;
      if (!agentID || (scope.direct === false && !scope.agents.some((agent) => agent.id === agentID))) return;
      const rect = link.getBoundingClientRect();
      setMenu({ agentID, path, source: link, left: event.clientX || rect.left, top: event.clientY || rect.bottom });
    }
    panel.addEventListener("click", select, true);
    panel.addEventListener("contextmenu", select, true);
    return () => {
      panel.removeEventListener("click", select, true);
      panel.removeEventListener("contextmenu", select, true);
    };
  }, [scope.direct, scope.defaultAgentID, scope.agents]);
  return (
    <>
      <span ref={marker} hidden />
      {menu &&
        createPortal(
          <WorkspacePathActions
            key={menu.path}
            anchor={{
              left: menu.left,
              top: menu.top,
              close: () => {
                setMenu(null);
                menu.source.focus({ preventScroll: true });
              },
            }}
            roomID={scope.roomID}
            workspaceDir={scope.workspaceDir}
            accountKey={scope.workspaceAccess?.accountKey}
            reference={{
              source: "workspace",
              agent_id: menu.agentID,
              path: menu.path,
              name: menu.path.split("/").at(-1)!,
              label: menu.path,
            }}
            t={t}
          />,
          document.body,
        )}
    </>
  );
}
