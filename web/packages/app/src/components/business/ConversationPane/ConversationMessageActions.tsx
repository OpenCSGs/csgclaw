import styles from "./ConversationMemory.module.css";
import threadStyles from "./ConversationThreads.module.css";
import { resourceMessageText } from "@/models/conversationResources";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import { DiagnosticMessageAction } from "@/components/business/TurnDiagnostics";
import { diagnosticReference } from "@/models/diagnostics";
import { messageTokenUsage } from "@/models/tokenUsage";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { AttachmentFileMenu } from "@/components/business/ChatSidePanel";
import { Check, Ellipsis } from "lucide-react";
import { resolveRequestPath } from "@/api/client";
import { isFileCard, type MessageAttachment } from "@/models/attachments";
import { flattenMentionText } from "@/components/business/MessageContent";
import type { TranslateFn } from "@/models/conversations";
import { renderSlashCommandPreviewText } from "@/models/slashCommands";
import { CopyMessageIcon, ReplyMessageIcon } from "./MessageActionIcons";
import { MessageTokenUsage } from "./MessageTokenUsage/MessageTokenUsage";
import type { VoidOrPromise } from "./types";

export type ConversationMessageActionsProps = {
  showTokenUsage?: boolean;
  copyContent?: string | null;
  metadata?: Record<string, unknown> | null;
  className?: string;
  leading?: ReactNode;
  content?: string | null;
  image?: MessageAttachment | null;
  roomID?: string;
  attachments?: readonly MessageAttachment[] | null;
  onOpenThread?: () => VoidOrPromise;
  onForgetMemory?: () => Promise<void>;
  t: TranslateFn;
};

export function ConversationMessageActions({
  showTokenUsage = true,
  copyContent,
  metadata,
  className = "",
  content,
  image,
  roomID,
  attachments,
  leading,
  onOpenThread,
  onForgetMemory,
  t,
}: ConversationMessageActionsProps) {
  const [forgetState, setForgetState] = useState<"idle" | "busy" | "done" | "error">("idle");
  const [copied, setCopied] = useState(false);
  const [copying, setCopying] = useState(false);
  const [copyError, setCopyError] = useState("");
  const copiedTimerRef = useRef<number | null>(null);
  const hasMemory = Boolean(onForgetMemory);
  const previousMemory = useRef(hasMemory);
  const copyText =
    copyContent ?? flattenMentionText(resourceMessageText(renderSlashCommandPreviewText(content), metadata));
  const imageURL = image?.download_url || image?.preview_url || "";
  const canCopy = Boolean(imageURL || copyText.replace(/\u200b/g, ""));
  const files = attachments?.filter(isFileCard);
  const fileLabel = files?.length === 1 ? t("chatFileActions", { name: files[0].name }) : t("chatMessageFileActions");
  const usage = showTokenUsage ? messageTokenUsage(metadata) : null;
  const copyLabel = copied
    ? t("copiedToClipboard")
    : copying && imageURL
      ? t("copyingImage")
      : imageURL
        ? t("copyImage")
        : t("copyToClipboard");

  useEffect(() => {
    if (hasMemory && !previousMemory.current) setForgetState("idle");
    previousMemory.current = hasMemory;
  }, [hasMemory]);

  useEffect(
    () => () => {
      if (copiedTimerRef.current != null) {
        window.clearTimeout(copiedTimerRef.current);
      }
    },
    [],
  );

  async function copyMessage() {
    if (!canCopy || copying) return;
    setCopyError("");
    setCopied(false);
    setCopying(true);
    try {
      if (imageURL) {
        await writeImageToClipboard(imageURL);
      } else if (!(await writeTextToClipboard(copyText))) {
        throw new Error("copy_failed");
      }
    } catch {
      setCopyError(t(imageURL ? "copyImageFailed" : "copyTextFailed"));
      return;
    } finally {
      setCopying(false);
    }
    setCopied(true);
    if (copiedTimerRef.current != null) {
      window.clearTimeout(copiedTimerRef.current);
    }
    copiedTimerRef.current = window.setTimeout(() => {
      copiedTimerRef.current = null;
      setCopied(false);
    }, 2000);
  }

  if (
    !canCopy &&
    !(roomID && files?.length) &&
    !onOpenThread &&
    !leading &&
    !onForgetMemory &&
    forgetState === "idle" &&
    !diagnosticReference(metadata) &&
    !usage
  ) {
    return null;
  }

  return (
    <div
      className={`message-action-controls ${className} ${onForgetMemory || forgetState !== "idle" ? "has-memory-action" : ""} ${leading ? "has-leading" : ""} ${usage ? "has-token-usage" : ""}`.trim()}
    >
      {leading ? <span className="message-action-leading">{leading}</span> : null}
      {onForgetMemory || forgetState === "done" ? (
        <span className={styles.updated} role="status">
          <Check aria-hidden="true" />
          {t(forgetState === "done" ? "agentMemoryForgotten" : "agentMemoryUpdated")}
        </span>
      ) : null}
      {onForgetMemory ? (
        <button
          type="button"
          className={styles.forget}
          disabled={forgetState === "busy"}
          onClick={async () => {
            setForgetState("busy");
            try {
              await onForgetMemory();
              setForgetState("done");
            } catch {
              setForgetState("error");
            }
          }}
        >
          {t("agentMemoryForget")}
        </button>
      ) : null}
      {forgetState === "error" ? <span role="alert">{t("agentMemoryUpdateFailed")}</span> : null}
      <DiagnosticMessageAction metadata={metadata} t={t} iconOnly />
      {canCopy ? (
        <button
          type="button"
          className="message-action-button copy-message-button"
          aria-label={copyLabel}
          data-tooltip={copyLabel}
          data-tooltip-side="top"
          disabled={copying}
          onClick={() => void copyMessage()}
        >
          {copied ? <Check aria-hidden="true" /> : <CopyMessageIcon />}
        </button>
      ) : null}
      {copyError ? (
        <span className="message-copy-error" role="alert">
          {copyError}
        </span>
      ) : null}
      {onOpenThread ? (
        <button
          type="button"
          className="message-action-button thread-hover-button"
          aria-label={t("replyInThread")}
          data-tooltip={t("replyInThread")}
          data-tooltip-side="top"
          onClick={() => void onOpenThread()}
        >
          <ReplyMessageIcon />
        </button>
      ) : null}
      {roomID && files?.length ? (
        <AttachmentFileMenu roomID={roomID} files={files} t={t}>
          <button
            className={`message-action-button ${threadStyles["file-menu"]}`}
            type="button"
            aria-label={fileLabel}
            data-tooltip={t("chatMessageFileActions")}
            data-tooltip-side="bottom"
          >
            <Ellipsis aria-hidden="true" />
          </button>
        </AttachmentFileMenu>
      ) : null}
      {usage ? <MessageTokenUsage usage={usage} t={t} /> : null}
    </div>
  );
}

async function writeImageToClipboard(url: string): Promise<void> {
  if (!navigator.clipboard?.write || typeof ClipboardItem === "undefined") throw new Error("clipboard_unavailable");
  // Start the clipboard write during the click gesture. Safari requires this;
  // fetching/decoding first can lose user activation before clipboard.write.
  const item = new ClipboardItem({ "image/png": loadClipboardPNG(url) });
  await navigator.clipboard.write([item]);
}

async function loadClipboardPNG(url: string): Promise<Blob> {
  const response = await fetch(resolveRequestPath(url), { credentials: "same-origin", referrerPolicy: "no-referrer" });
  if (!response.ok) throw new Error("image_download_failed");
  const blob = await response.blob();
  if (blob.type === "image/png") return blob;
  const bitmap = await createImageBitmap(blob);
  try {
    const canvas = document.createElement("canvas");
    canvas.width = bitmap.width;
    canvas.height = bitmap.height;
    const context = canvas.getContext("2d");
    if (!context) throw new Error("image_decode_failed");
    context.drawImage(bitmap, 0, 0);
    return await new Promise<Blob>((resolve, reject) =>
      canvas.toBlob((png) => (png ? resolve(png) : reject(new Error("image_encode_failed"))), "image/png"),
    );
  } finally {
    bitmap.close();
  }
}
