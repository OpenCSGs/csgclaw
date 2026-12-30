import type { ReactNode } from "react";
import type { AttachmentPreviewItem } from "@/models/attachments";

export type DocumentPreviewRequest = {
  anchor?: HTMLElement | null;
  index: number;
  items: AttachmentPreviewItem[];
};

export type DocumentPreviewPanelProps = DocumentPreviewRequest & {
  mode?: "overlay" | "panel" | "embedded";
  onClose: () => void;
  onDownload?: () => void;
  onReference?: () => void;
  active?: boolean;
  titleIcon?: ReactNode;
  toolbarAccessory?: ReactNode;
  embeddedBackControl?: ReactNode;
  onIndexChange: (index: number) => void;
  t: (key: string, params?: Record<string, string | number>) => string;
};

export type PreviewKind =
  | "video"
  | "audio"
  | "docx"
  | "html"
  | "image"
  | "markdown"
  | "pdf"
  | "powerpoint"
  | "spreadsheet"
  | "text"
  | "unsupported";
