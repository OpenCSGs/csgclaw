import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import { useNavigate } from "react-router-dom";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { workspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { pathForPane, WorkspacePaneTypes } from "@/models/routing";
import { DriveTransferPanel } from "./DriveTransferPanel";
import { DriveTransfersContext, useDriveTransferQueue } from "./useDriveTransfers";

export function DriveTransfersProvider({ children }: { children: ReactNode }) {
  const { sidebarProps, t } = useWorkspaceControllerContext();
  const { accountKey } = workspaceAccess(sidebarProps?.authStatus);
  const transfers = useDriveTransferQueue(accountKey);
  const navigate = useNavigate();

  function openDir(directory: string) {
    if (transfers.view.current) return transfers.view.current.openDir(directory);
    navigate({
      pathname: pathForPane({ type: WorkspacePaneTypes.drive }),
      search: directory ? new URLSearchParams({ dir: directory }).toString() : "",
    });
  }

  return (
    <DriveTransfersContext.Provider value={transfers}>
      {children}
      {transfers.rows.length > 0 &&
        createPortal(
          <DriveTransferPanel transfers={transfers} openDir={openDir} t={t} />,
          transfers.preview ?? document.body,
        )}
    </DriveTransfersContext.Provider>
  );
}
