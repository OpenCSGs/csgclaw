import conversationAttachmentsStyles from "./ConversationAttachments.module.css";
import conversationPaneStyles from "./ConversationPane.module.css";
import { useCallback, useEffect, useRef, useState, type WheelEvent } from "react";
import { ChevronLeft, ChevronRight, X } from "lucide-react";
import { resolveRequestPath } from "@/api/client";
import type { DocumentPreviewRequest } from "@/components/business/DocumentPreviewPanel";
import { FileTypeIcon } from "@/components/business/FileTypeIcon";
import { Button, Tooltip } from "@/components/ui";
import {
  formatAttachmentSize,
  isFileCard,
  isImageAttachment,
  splitAttachmentFilename,
  type ComposerAttachmentDraft,
  type AttachmentPreviewItem,
  type MessageAttachment,
} from "@/models/attachments";
import type { TranslateFn } from "@/models/conversations";

type AttachmentDraftStatus = "failed" | "idle" | "uploading";

export function AttachmentDraftStrip({
  drafts,
  progress = 0,
  status = "idle",
  t,
  onPreviewAttachment,
  onRemove,
}: {
  drafts: readonly ComposerAttachmentDraft[];
  progress?: number;
  status?: AttachmentDraftStatus;
  t: TranslateFn;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
  onRemove: (id: string) => void;
}) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const [scrollState, setScrollState] = useState({
    canScrollLeft: false,
    canScrollRight: false,
    overflowing: false,
  });
  const updateScrollState = useCallback(() => {
    const element = scrollRef.current;
    if (!element) return;
    const maxScrollLeft = Math.max(0, element.scrollWidth - element.clientWidth);
    const nextState = {
      canScrollLeft: element.scrollLeft > 1,
      canScrollRight: element.scrollLeft < maxScrollLeft - 1,
      overflowing: maxScrollLeft > 1,
    };
    setScrollState((current) =>
      current.canScrollLeft === nextState.canScrollLeft &&
      current.canScrollRight === nextState.canScrollRight &&
      current.overflowing === nextState.overflowing
        ? current
        : nextState,
    );
  }, []);

  useEffect(() => {
    updateScrollState();
    const element = scrollRef.current;
    if (!element) return undefined;
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(updateScrollState);
    observer?.observe(element);
    window.addEventListener("resize", updateScrollState);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", updateScrollState);
    };
  }, [drafts.length, updateScrollState]);

  if (drafts.length === 0) return null;

  function scrollByAttachment(direction: -1 | 1) {
    const element = scrollRef.current;
    if (!element) return;
    const firstAttachment = element.querySelector<HTMLElement>(".attachment-draft");
    const gap = Number.parseFloat(window.getComputedStyle(element).columnGap || "0") || 0;
    const attachmentWidth = firstAttachment?.getBoundingClientRect().width || Math.max(element.clientWidth * 0.75, 160);
    element.scrollLeft += direction * (attachmentWidth + gap);
    updateScrollState();
  }

  function handleWheel(event: WheelEvent<HTMLDivElement>) {
    const element = scrollRef.current;
    if (!element || !scrollState.overflowing || Math.abs(event.deltaY) <= Math.abs(event.deltaX)) return;
    const maxScrollLeft = Math.max(0, element.scrollWidth - element.clientWidth);
    const nextScrollLeft = Math.max(0, Math.min(maxScrollLeft, element.scrollLeft + event.deltaY));
    if (nextScrollLeft === element.scrollLeft) return;
    event.preventDefault();
    element.scrollLeft = nextScrollLeft;
    updateScrollState();
  }

  const previewItems = drafts.filter((draft) => draft.file).map(draftPreviewItem);
  const shellClassName = [
    "attachment-draft-strip-shell",
    scrollState.canScrollLeft ? "can-scroll-left" : "",
    scrollState.canScrollRight ? "can-scroll-right" : "",
  ]
    .filter(Boolean)
    .join(" ");
  return (
    <div className={shellClassName}>
      <div
        ref={scrollRef}
        className={conversationAttachmentsStyles["attachment-draft-strip"]}
        role="list"
        aria-label={t("attachments")}
        onScroll={updateScrollState}
        onWheel={handleWheel}
      >
        {drafts.map((draft) => (
          <AttachmentDraftItem
            key={draft.id}
            draft={draft}
            progress={progress}
            status={status}
            t={t}
            onPreview={(anchor) =>
              onPreviewAttachment?.({
                anchor,
                index: previewItems.findIndex((item) => item.id === draft.id),
                items: previewItems,
              })
            }
            onRemove={onRemove}
          />
        ))}
      </div>
      {scrollState.canScrollLeft ? (
        <span className={`${conversationAttachmentsStyles["attachment-scroll-fade"]} is-previous`} aria-hidden="true" />
      ) : null}
      {scrollState.canScrollRight ? (
        <span className={`${conversationAttachmentsStyles["attachment-scroll-fade"]} is-next`} aria-hidden="true" />
      ) : null}
      {scrollState.canScrollLeft ? (
        <Tooltip content={t("attachmentsScrollPrevious")}>
          <Button
            aria-label={t("attachmentsScrollPrevious")}
            className={`${conversationAttachmentsStyles["attachment-scroll-button"]} is-previous`}
            iconOnly
            size="sm"
            variant="secondaryGray"
            onClick={() => scrollByAttachment(-1)}
          >
            <ChevronLeft aria-hidden="true" size={16} />
          </Button>
        </Tooltip>
      ) : null}
      {scrollState.canScrollRight ? (
        <Tooltip content={t("attachmentsScrollNext")}>
          <Button
            aria-label={t("attachmentsScrollNext")}
            className={`${conversationAttachmentsStyles["attachment-scroll-button"]} is-next`}
            iconOnly
            size="sm"
            variant="secondaryGray"
            onClick={() => scrollByAttachment(1)}
          >
            <ChevronRight aria-hidden="true" size={16} />
          </Button>
        </Tooltip>
      ) : null}
    </div>
  );
}

function AttachmentDraftItem({
  draft,
  progress,
  status,
  t,
  onPreview,
  onRemove,
}: {
  draft: ComposerAttachmentDraft;
  progress: number;
  status: AttachmentDraftStatus;
  t: TranslateFn;
  onPreview: (anchor: HTMLElement) => void;
  onRemove: (id: string) => void;
}) {
  const previewURL = useObjectURL(draft.file ?? null);
  const removeLabel = t("removeAttachmentNamed", { name: draft.name });
  const previewLabel = t("previewAttachmentNamed", { name: draft.name });
  const filename = splitAttachmentFilename(draft.name);
  const size =
    status === "uploading"
      ? t("attachmentUploadingProgress", { progress: Math.max(0, Math.min(100, Math.round(progress))) })
      : status === "failed"
        ? t("attachmentUploadFailed")
        : formatAttachmentSize(draft.sizeBytes);
  const fileContent = (
    <>
      {isImageAttachment(draft) && previewURL ? (
        <img className={conversationAttachmentsStyles["attachment-draft-preview"]} src={previewURL} alt="" />
      ) : (
        <span className={conversationAttachmentsStyles["attachment-file-icon"]} aria-hidden="true">
          <FileTypeIcon name={draft.name} mediaType={draft.mediaType} />
        </span>
      )}
      <AttachmentMeta
        name={draft.name}
        size={draft.directPath ? t("directFilePath") : draft.file ? size : t("attachmentReselect")}
        filename={filename}
      />
    </>
  );
  const previewClass = conversationAttachmentsStyles["attachment-draft-preview-link"];
  return (
    <div
      className={`attachment-draft ${isImageAttachment(draft) ? "is-image" : ""} is-${status}`.trim()}
      role="listitem"
    >
      {draft.file ? (
        <button
          type="button"
          aria-label={previewLabel}
          className={previewClass}
          title={previewLabel}
          onClick={(event) => onPreview(event.currentTarget)}
        >
          {fileContent}
        </button>
      ) : (
        <div className={previewClass}>{fileContent}</div>
      )}
      <Tooltip content={removeLabel}>
        <Button
          aria-label={removeLabel}
          className={conversationAttachmentsStyles["attachment-remove-button"]}
          disabled={status === "uploading"}
          iconOnly
          size="sm"
          variant="tertiaryGray"
          onClick={() => onRemove(draft.id)}
        >
          <X aria-hidden="true" size={14} />
        </Button>
      </Tooltip>
      {status === "uploading" ? (
        <span
          className={conversationAttachmentsStyles["attachment-upload-progress"]}
          role="progressbar"
          aria-label={t("attachmentUploadingNamed", { name: draft.name })}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.max(0, Math.min(100, Math.round(progress)))}
        >
          <span style={{ width: `${Math.max(0, Math.min(100, progress))}%` }} />
        </span>
      ) : null}
    </div>
  );
}

export function MessageAttachments({
  attachments,
  t,
  onPreviewAttachment,
  generation = false,
}: {
  generation?: boolean;
  attachments?: readonly MessageAttachment[] | null;
  t: TranslateFn;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
}) {
  if (!attachments?.length) return null;
  const items = attachments.map(messagePreviewItem);
  const indexed = attachments.map((attachment, index) => ({ attachment, index }));
  const images = indexed.filter(({ attachment }) => isImageAttachment(attachment));
  const videos = indexed.filter(({ attachment }) => String(attachment.media_type || "").startsWith("video/"));
  const files = indexed.filter(({ attachment }) => isFileCard(attachment));
  return (
    <div
      className={conversationPaneStyles["message-attachments"]}
      data-generation={generation ? "" : undefined}
      data-single-media={generation && attachments.length === 1 && images.length + videos.length === 1 ? "" : undefined}
    >
      {images.length > 0 ? (
        <div className={conversationPaneStyles["message-attachment-grid"]}>
          {images.map(({ attachment, index }) => (
            <Tooltip key={attachment.id} content={attachment.name}>
              <button
                type="button"
                className={conversationPaneStyles["message-image-attachment"]}
                aria-label={t("previewAttachmentNamed", { name: attachment.name })}
                onClick={(event) => onPreviewAttachment?.({ anchor: event.currentTarget, index, items })}
              >
                <img
                  src={resolveRequestPath(attachment.preview_url || attachment.download_url)}
                  alt={attachment.name}
                  decoding="async"
                  loading="lazy"
                  referrerPolicy="no-referrer"
                />
              </button>
            </Tooltip>
          ))}
        </div>
      ) : null}
      {videos.map(({ attachment }) => (
        <video
          key={attachment.id}
          className={conversationAttachmentsStyles["message-video-attachment"]}
          controls
          preload="metadata"
        >
          <source src={resolveRequestPath(attachment.download_url)} type={attachment.media_type} />
          {attachment.name}
        </video>
      ))}
      {files.length > 0 ? (
        <div className={conversationAttachmentsStyles["message-file-list"]}>
          {files.map(({ attachment, index }) => {
            const filename = splitAttachmentFilename(attachment.name || t("attachment"));
            return (
              <Tooltip key={attachment.id} content={attachment.name}>
                <button
                  type="button"
                  className={conversationAttachmentsStyles["message-file-attachment"]}
                  aria-label={t("previewAttachmentNamed", { name: attachment.name })}
                  onClick={(event) => onPreviewAttachment?.({ anchor: event.currentTarget, index, items })}
                >
                  <span className={conversationAttachmentsStyles["message-file-type-icon"]} aria-hidden="true">
                    <FileTypeIcon name={attachment.name} mediaType={attachment.media_type} />
                  </span>
                  <AttachmentMeta
                    name={attachment.name || t("attachment")}
                    size={formatAttachmentSize(attachment.size_bytes)}
                    filename={filename}
                  />
                </button>
              </Tooltip>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}

function AttachmentMeta({
  name,
  size,
  filename,
}: {
  name: string;
  size: string;
  filename: ReturnType<typeof splitAttachmentFilename>;
}) {
  return (
    <span className={conversationAttachmentsStyles["attachment-draft-meta"]}>
      <span className={conversationAttachmentsStyles["attachment-name"]} title={name}>
        <span className={conversationAttachmentsStyles["attachment-name-stem"]}>{filename.stem}</span>
        {filename.extension ? (
          <span className={conversationAttachmentsStyles["attachment-name-extension"]}>{filename.extension}</span>
        ) : null}
      </span>
      <span className={conversationAttachmentsStyles["attachment-size"]}>{size}</span>
    </span>
  );
}

function draftPreviewItem(draft: ComposerAttachmentDraft): AttachmentPreviewItem {
  return { file: draft.file, id: draft.id, mediaType: draft.mediaType, name: draft.name, sizeBytes: draft.sizeBytes };
}

function messagePreviewItem(attachment: MessageAttachment): AttachmentPreviewItem {
  return {
    downloadURL: resolveRequestPath(attachment.download_url),
    id: attachment.id,
    mediaType: attachment.media_type,
    name: attachment.name,
    previewURL: resolveRequestPath(attachment.preview_url || attachment.download_url),
    sizeBytes: attachment.size_bytes,
  };
}

function useObjectURL(file: File | null): string {
  const [url, setURL] = useState("");
  useEffect(() => {
    if (!file) {
      setURL("");
      return undefined;
    }
    const nextURL = URL.createObjectURL(file);
    setURL(nextURL);
    return () => URL.revokeObjectURL(nextURL);
  }, [file]);
  return url;
}
