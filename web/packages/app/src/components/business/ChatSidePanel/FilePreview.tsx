import type { ReactNode } from "react";
import { HTMLBrowserTab } from "./HTMLBrowserTab";
import {
  DocumentPreviewPanel,
  documentPreviewKind,
  type DocumentPreviewPanelProps,
} from "@/components/business/DocumentPreviewPanel";
import type { AttachmentPreviewItem } from "@/models/attachments";

type FilePreviewProps = Pick<
  DocumentPreviewPanelProps,
  "active" | "onClose" | "onDownload" | "onReference" | "toolbarAccessory" | "titleIcon" | "t"
> & {
  item: AttachmentPreviewItem;
  sourceKey: string;
  browserHeader?: ReactNode;
  onPopup?: (url: string) => void;
};

export function FilePreview({ item, sourceKey, browserHeader, onPopup, active = true, ...panel }: FilePreviewProps) {
  if (documentPreviewKind(item) === "html") {
    return (
      <>
        {browserHeader}
        <HTMLBrowserTab item={item} sourceKey={sourceKey} active={active} onPopup={onPopup} t={panel.t} />
      </>
    );
  }
  return (
    <DocumentPreviewPanel
      items={[item]}
      index={0}
      mode="embedded"
      active={active}
      onIndexChange={() => {}}
      {...panel}
    />
  );
}
