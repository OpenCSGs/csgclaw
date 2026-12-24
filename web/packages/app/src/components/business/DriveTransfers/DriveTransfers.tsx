import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { workspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { DriveTransferPanel } from "./DriveTransferPanel";
import { DriveTransfersContext, useDriveTransferQueue } from "./useDriveTransfers";

export function DriveTransfersProvider({ children }: { children: ReactNode }) {
  const { sidebarProps, t } = useWorkspaceControllerContext();
  const { accountKey } = workspaceAccess(sidebarProps?.authStatus);
  const transfers = useDriveTransferQueue(accountKey);

  return (
    <DriveTransfersContext.Provider value={transfers}>
      {children}
      {(transfers.anchor || transfers.rows.length > 0 || transfers.duplicates.length > 0) &&
        createPortal(
          <DriveTransferPanel transfers={transfers} t={t} />,
          transfers.preview ?? transfers.anchor ?? document.body,
        )}
    </DriveTransfersContext.Provider>
  );
}
