import type { ReactNode } from "react";
import type { IMMessage, MessageMention, TranslateFn } from "@/models/conversations";
import type { MessageAttachment } from "@/models/attachments";
import type { RenderedCitation } from "./markdown";

export type CitationSelection = {
  activeID: string;
  anchor: HTMLButtonElement;
  cited: RenderedCitation[];
};

export type CitationSelectHandler = (selection: CitationSelection) => void;

export type MessageLike = {
  id?: string;
  attachments?: readonly MessageAttachment[] | null;
  metadata?: IMMessage["metadata"];
  mentions?: readonly MessageMention[] | null;
  [key: string]: unknown;
};

export type MessageAction = {
  confirm?: string;
  id: string;
  label: string;
  style?: "danger" | "default" | string;
};

export type MessageActionFeedback = {
  desktopPermission?: { room: string; code: "desktop_screen_permission" | "desktop_input_permission" };
  key?: string;
  message?: string;
  tone?: "error" | "info" | "success";
};

export type StructuredMessagePayload = {
  badge?: string;
  code?: string;
  codeSummary?: string;
  link?: string;
  meta?: Array<{ label: string; value: string }>;
  payload?: string;
  payloadSummary?: string;
  subtitle?: string;
  summary?: string;
  title: string;
};

export type ActionCardPayload = StructuredMessagePayload & {
  actions: MessageAction[];
  fallback?: string;
  kind: "action_card";
};

export type ParsedStructuredMessage = StructuredMessagePayload | ActionCardPayload;

export type ProgressControlSlots = { header?: ReactNode; footer?: ReactNode; messageMeta?: ReactNode };

export type MessageContentProps = {
  agentReport?: boolean;
  agentFormatting?: boolean;
  chatTypography?: boolean;
  copyContent?: string;
  allowLegacyToolFormat?: boolean;
  videoMessages?: IMMessage[];
  progressControls?: ProgressControlSlots | null;
  showTurnProgress?: boolean;
  actionBusy?: string;
  actionFeedback?: MessageActionFeedback | null;
  content?: string | null;
  enableLongMessageCollapse?: boolean;
  longMessageExpanded?: boolean;
  message?: MessageLike | null;
  onLongMessageExpandedChange?: (expanded: boolean) => void;
  onQuestionSelect?: (activityID: string, questionID?: string, optionIndex?: number) => void;
  onCitationSelect?: CitationSelectHandler;
  onAction?: (action: MessageAction, message?: MessageLike | null) => void;
  t?: TranslateFn;
};
