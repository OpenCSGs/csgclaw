import { useCallback, useRef, useState } from "react";
import { DialogCloseButton, DialogContent, DialogRoot, DialogTitle } from "@/components/ui";
import type { AgentDetailSidePanelProps } from "@/hooks/workspace/types";
import { AgentView } from "../AgentView";
import type { AgentDetailPaneHandle } from "../AgentDetailPane";
import "./AgentDetailSidePanel.css";

function hasBlockingAgentDetailChangesAfterMetadataCommit(
  props: Pick<AgentDetailSidePanelProps, "draft" | "hasUnsavedChanges" | "hasUnsavedDescription" | "savedDraft">,
  committedFields: ReturnType<AgentDetailPaneHandle["commitActiveMetadataEdit"]>,
): boolean {
  if (props.hasUnsavedDescription) return true;
  if (!props.hasUnsavedChanges) {
    return false;
  }
  if (!committedFields.length || !props.draft || !props.savedDraft) {
    return true;
  }
  const normalizedDraft = { ...props.draft };
  committedFields.forEach((field) => {
    normalizedDraft[field] = props.savedDraft?.[field] ?? "";
  });
  return JSON.stringify(normalizedDraft) !== JSON.stringify(props.savedDraft);
}

export function AgentDetailSidePanel({ onClose, onOpenDM, onNewTask, ...props }: AgentDetailSidePanelProps) {
  const [dialogPortalContainer, setDialogPortalContainer] = useState<HTMLDivElement | null>(null);
  const detailPaneRef = useRef<AgentDetailPaneHandle | null>(null);
  const initialFocusRef = useRef<HTMLButtonElement | null>(null);
  const requestClose = useCallback(
    (restoreFocus = true) => {
      const committedFields = detailPaneRef.current?.commitActiveMetadataEdit() ?? [];
      const skipUnsavedCheck = !hasBlockingAgentDetailChangesAfterMetadataCommit(props, committedFields);
      return onClose(restoreFocus, { skipUnsavedCheck });
    },
    [onClose, props],
  );
  const handleOpenDM = useCallback(
    async (...args: Parameters<typeof onOpenDM>) => {
      if ((await requestClose(false)) === false) {
        return;
      }
      await onOpenDM(...args);
    },
    [onOpenDM, requestClose],
  );

  return (
    <DialogRoot open onOpenChange={(open) => (!open ? requestClose() : undefined)}>
      <DialogContent
        ref={setDialogPortalContainer}
        aria-describedby={undefined}
        aria-modal="true"
        className="agent-detail-side-panel"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          initialFocusRef.current?.focus({ preventScroll: true });
        }}
        onEscapeKeyDown={(event) => {
          const canceledFields = detailPaneRef.current?.cancelActiveMetadataEdit() ?? [];
          if (canceledFields.length) {
            event.preventDefault();
          }
        }}
        overlayClassName="agent-detail-drawer-backdrop"
      >
        <div className="agent-detail-side-panel-bar">
          <DialogCloseButton
            ref={initialFocusRef}
            className="icon-button agent-detail-side-panel-close"
            label={props.t("close")}
            title=""
          />
          <DialogTitle className="agent-detail-side-panel-title">{props.t("agentDetailPanel")}</DialogTitle>
        </div>
        <div className="agent-detail-side-panel-body">
          <AgentView
            ref={detailPaneRef}
            {...props}
            dialogPortalContainer={dialogPortalContainer}
            onOpenDM={handleOpenDM}
            onNewTask={
              onNewTask
                ? async (item) => {
                    if ((await requestClose(false)) !== false) onNewTask(item);
                  }
                : undefined
            }
          />
        </div>
      </DialogContent>
    </DialogRoot>
  );
}
