import mentionPickerStyles from "./MentionPicker.module.css";
import composerTokenStyles from "./ComposerTokens.module.css";
import { useComposerCompact } from "@/shared/layout/useComposerCompact";
import conversationSendButtonStyles from "./ConversationSendButton.module.css";
import conversationComposerStyles from "./ConversationComposer.module.css";
import workingTurnStyles from "./WorkingTurn.module.css";
import "@/components/business/ResourceTag";
import {
  ConversationResourcePicker,
  useComposerResourcePicker,
  type ComposerResourceProps,
} from "@/components/business/ConversationResourcePicker";
import { ComposerSpeech } from "./ComposerSpeech";
import { ComposerAddMenu } from "./ComposerAddMenu";
import { canSendComposer, selectedResources } from "@/models/conversationResources";
import type { ChatFileScope } from "@/components/business/ChatSidePanel/types";
import { useFileMentions } from "./FileMentionPicker";
import type { SkillContinuation } from "@/models/slashCommands";
import { WorkingTurnStatus } from "./WorkingTurnStatus";
import { memo, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, RefObject, ReactNode } from "react";
import { ArrowUp, Eraser, Navigation, RotateCcw, Square, Undo2 } from "lucide-react";
import { CLIProxyAuthControl } from "@/components/business/ProfileControls";
import { ComposerDraftSaveNotice } from "@/components/business/ComposerDraftSaveNotice";
import type { DocumentPreviewRequest } from "@/components/business/DocumentPreviewPanel";
import { DismissibleInlineError, Button, Tooltip } from "@/components/ui";
import type { CLIProxyAuthStatusMap } from "@/hooks/workspace/useCLIProxyAuthStatuses";
import type { AgentProfileLike } from "@/models/agents";
import type { ComposerAttachmentDraft } from "@/models/attachments";
import type { QuoteChip } from "@/models/composerQuotes";
import { providerNeedsAuth } from "@/models/agents";
import {
  insertComposerSegmentsAtSelection,
  insertPlainTextAtSelection,
  placeCaretAtEnd,
  normalizeTextMentions,
  removeComposerResourceToken,
  type ComposerMentionUser,
  type ComposerSegment,
} from "@/models/composer";
import type { TranslateFn } from "@/models/conversations";
import {
  composerActionSuggestions,
  slashCommandLabel,
  slashCommandDisplayDescription,
  type SlashPickerCandidate,
} from "@/models/slashCommands";
import { MentionPicker } from "./MentionPicker";
import type { ScionReference } from "@/api/scionRooms";
import { SlashPicker } from "./SlashPicker";
import { AttachmentDraftStrip } from "./ConversationAttachments";
import { ComposerQuoteChips } from "./ComposerQuoteChips";
import { dataTransferHasFiles, filesFromDataTransfer } from "./attachmentFiles";
import {
  type ComposerSendStatus,
  type ConversationWorkingParticipant,
  type MentionPickerUser,
  type VoidOrPromise,
} from "./types";

export type ConversationComposerProps = ComposerResourceProps & {
  textOnly?: boolean;
  speechRoomID?: string;
  fileScope?: ChatFileScope;
  authBusyProvider: string;
  authStatuses: CLIProxyAuthStatusMap;
  composerDisabled: boolean;
  composerDisabledReason?: string;
  composerError: string;
  managerDirect?: boolean;
  draftSegments: ComposerSegment[];
  draftText: string;
  attachmentDrafts?: ComposerAttachmentDraft[];
  quoteChips?: readonly QuoteChip[];
  onRemoveQuote?: (id: string) => void;
  removedAttachmentCount?: number;
  removedAttachmentName?: string;
  sendError?: string;
  sendProgress?: number;
  sendStatus?: ComposerSendStatus;
  editorRef: RefObject<HTMLDivElement | null>;
  managerProfile?: AgentProfileLike | null;
  managerProvider: string;
  mentionCandidates: MentionPickerUser[];
  mentionIndex: number;
  mentionableUsersByName: Map<string, ComposerMentionUser>;
  scionReferences?: ScionReference[];
  scionReferenceRepositories?: string[];
  scionReferenceRepository?: string;
  scionReferenceOpen?: boolean;
  scionReferenceIndex?: number;
  scionReferenceLoading?: boolean;
  scionReferenceError?: string;
  onApplyScionReference?: (reference: ScionReference) => void;
  onSelectScionReferenceRepository?: (repository: string) => void;
  onSwitchScionReferenceRepository?: () => void;
  onApplyMention: (user: MentionPickerUser) => void;
  onApplySlashCandidate: (name: string) => void;
  onAddAttachments?: (files: File[]) => void;
  onComposerCompositionEnd: () => void;
  onComposerCompositionStart: () => void;
  onComposerKeyDown: (event: ReactKeyboardEvent<HTMLElement>, blockSend?: boolean) => void;
  onProviderLogin: (provider: string) => VoidOrPromise;
  onPreviewAttachment?: (request: DocumentPreviewRequest) => void;
  onRetrySend?: () => VoidOrPromise;
  onRetrySaveDraft?: () => void;
  onDismissDraftSaveError?: () => void;
  onSendMessage: () => VoidOrPromise;
  onSteerMessage?: () => VoidOrPromise;
  steerNotice?: string;
  onStopSend?: () => void;
  onUndoRemoveAttachment?: () => void;
  onStopWorkingTurn?: (participant: ConversationWorkingParticipant) => VoidOrPromise;
  onRemoveAttachment?: (id: string) => void;
  onClearDraft?: () => void;
  onSyncComposer: () => void;
  onWorkingAction?: (participant?: ConversationWorkingParticipant) => void;
  slashCandidates: SlashPickerCandidate[];
  slashIndex: number;
  slashContinuation?: SkillContinuation;
  slashPickerLoading: boolean;
  slashPickerOpen: boolean;
  t: TranslateFn;
  workingParticipants?: ConversationWorkingParticipant[];
  steerTarget?: ConversationWorkingParticipant;
  stoppableParticipant?: ConversationWorkingParticipant;
  toolbar?: ReactNode;
  statusSlot?: ReactNode;
  hideWorkingContextUsage?: boolean;
};

export const ConversationComposer = memo(function ConversationComposer({
  textOnly = false,
  speechRoomID,
  resourceAgentID,
  onPickResources,
  fileScope,
  authBusyProvider,
  authStatuses,
  composerDisabled,
  composerDisabledReason = "",
  composerError,
  managerDirect = false,
  onRetrySaveDraft,
  onDismissDraftSaveError,
  draftSegments,
  draftText,
  attachmentDrafts = [],
  quoteChips,
  onRemoveQuote,
  removedAttachmentCount = 0,
  removedAttachmentName = "",
  sendError = "",
  sendProgress = 0,
  sendStatus = "idle",
  editorRef,
  managerProfile,
  managerProvider,
  mentionCandidates,
  mentionIndex,
  mentionableUsersByName,
  scionReferences = [],
  scionReferenceRepositories = [],
  scionReferenceRepository = "",
  scionReferenceOpen = false,
  scionReferenceIndex = 0,
  scionReferenceLoading = false,
  scionReferenceError = "",
  slashCandidates,
  slashIndex,
  slashContinuation,
  slashPickerLoading,
  slashPickerOpen,
  t,
  workingParticipants = [],
  steerTarget,
  stoppableParticipant,
  toolbar,
  statusSlot,
  hideWorkingContextUsage = false,
  onApplyMention,
  onApplyScionReference,
  onSelectScionReferenceRepository,
  onSwitchScionReferenceRepository,
  onApplySlashCandidate,
  onAddAttachments,
  onComposerCompositionEnd,
  onComposerCompositionStart,
  onComposerKeyDown,
  onProviderLogin,
  onPreviewAttachment,
  onRetrySend,
  onRemoveAttachment = () => {},
  onClearDraft,
  onSendMessage,
  onSteerMessage,
  steerNotice = "",
  onStopSend,
  onStopWorkingTurn,
  onSyncComposer,
  onUndoRemoveAttachment,
  onWorkingAction,
}: ConversationComposerProps) {
  const fileMentions = useFileMentions({
    scope: fileScope,
    editorRef,
    onSync: onSyncComposer,
    people: mentionCandidates,
    personIndex: mentionIndex,
    onPerson: onApplyMention,
    t,
  });
  const sync = () => {
    onSyncComposer();
    fileMentions.sync();
  };
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const composerBoxRef = useRef<HTMLDivElement>(null);
  const composerRowRef = useRef<HTMLDivElement>(null);
  const activeScionOption = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    activeScionOption.current?.scrollIntoView({ block: "nearest" });
  }, [scionReferenceOpen, scionReferenceIndex, scionReferences.length, scionReferenceRepositories.length]);
  useComposerCompact(composerBoxRef, composerRowRef);
  const composerHelpId = useId();
  const isSending = sendStatus === "sending";
  const interactionDisabled = composerDisabled || isSending;
  const [speechActive, setSpeechActive] = useState(false);
  const resourcePicker = useComposerResourcePicker({
    resourceAgentID,
    onPickResources,
    editorRef,
    selected: selectedResources(draftSegments),
    disabled: interactionDisabled,
  });
  const canSend = canSendComposer(draftSegments, attachmentDrafts.length);
  const canSteer =
    Boolean(onSteerMessage) &&
    !composerDisabled &&
    !isSending &&
    draftText.trim().length > 0 &&
    attachmentDrafts.length === 0 &&
    // A file chip carries a reference the steer payload cannot carry, so it
    // counts as non-text alongside a resource chip.
    !draftSegments.some((segment) => segment.type === "resource" || segment.type === "file") &&
    Boolean(steerTarget);
  const needsAttachmentReselection = attachmentDrafts.some((draft) => !draft.file);
  const sendDisabled =
    speechActive || interactionDisabled || resourcePicker.active || !canSend || needsAttachmentReselection;
  const stopTarget =
    !isSending && !resourcePicker.active && !draftText.trim() && !canSend && onStopWorkingTurn
      ? stoppableParticipant
      : undefined;
  const stopping = Boolean(isSending || stopTarget);
  const sendLabel = isSending
    ? t("stopSending")
    : stopTarget
      ? t("conversationWorkingStopAria", { name: stopTarget.name })
      : t("send");
  const stopBusy = Boolean(stopTarget?.stopping || stopTarget?.stopSending);
  const actionTooltip = stopTarget?.stopping
    ? t("conversationWorkingStopping")
    : stopTarget?.stopSending
      ? t("conversationWorkingStopSending")
      : sendLabel;
  const placeholder = t(textOnly ? "cloudChatPlaceholder" : "inputPlaceholder");
  const actionSuggestions = useMemo(
    () => composerActionSuggestions(draftText, managerDirect),
    [draftText, managerDirect],
  );

  function handleFiles(files: File[]) {
    if (interactionDisabled || !onAddAttachments || files.length === 0) {
      return;
    }
    onAddAttachments(files);
  }

  return (
    <footer
      className={`composer ${conversationComposerStyles["composer"]}${workingParticipants.length > 0 ? " has-working-status" : ""}`}
    >
      {!resourcePicker.active && slashPickerOpen ? (
        <SlashPicker
          candidates={slashCandidates}
          activeIndex={slashIndex}
          continuation={slashContinuation}
          loading={slashPickerLoading}
          t={t}
          onSelect={(name) => onApplySlashCandidate(name)}
        />
      ) : null}
      {resourcePicker.active ? null : scionReferenceOpen ? (
        <div className={`mention-picker ${mentionPickerStyles["mention-picker"]}`} role="listbox" aria-label={t("scionReferencePickerLabel")}>
          <div aria-hidden="true" className={conversationComposerStyles.scionSearchHint}>{t("scionReferenceSearchHint")}</div>
          {scionReferenceLoading ? <div role="status">{t("loading")}</div> : null}
          {scionReferenceError ? <div role="status">{scionReferenceError}</div> : null}
          {!scionReferenceLoading && !scionReferenceError && scionReferenceRepository ? (
            <button
              type="button"
              className={mentionPickerStyles["mention-option"]}
              onMouseDown={(event) => event.preventDefault()}
              onClick={onSwitchScionReferenceRepository}
            >
              <span>{scionReferenceRepository} · {t("scionReferenceSwitchRepository")}</span>
            </button>
          ) : null}
          {!scionReferenceLoading && !scionReferenceError && scionReferenceRepositories.length > 0 ? (
            scionReferenceRepositories.map((repository, index) => (
              <button
                key={repository}
                ref={index === scionReferenceIndex ? activeScionOption : undefined}
                type="button"
                role="option"
                aria-selected={index === scionReferenceIndex}
                className={`${mentionPickerStyles["mention-option"]}${index === scionReferenceIndex ? " active" : ""}`}
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => onSelectScionReferenceRepository?.(repository)}
              >
                <span>{repository}</span>
              </button>
            ))
          ) : null}
          {!scionReferenceLoading && !scionReferenceError && scionReferenceRepositories.length === 0 && scionReferences.length === 0 ? (
            <div>{t("scionReferenceEmpty")}</div>
          ) : null}
          {scionReferences.map((reference, index) => (
            <button
              key={`${reference.repository}:${reference.object_type}:${reference.object_id}:${reference.revision ?? ""}`}
              ref={index === scionReferenceIndex ? activeScionOption : undefined}
              type="button"
              role="option"
              aria-selected={index === scionReferenceIndex}
              className={`${mentionPickerStyles["mention-option"]} ${conversationComposerStyles.scionOption}${index === scionReferenceIndex ? " active" : ""}`}
              onMouseDown={(event) => {
                event.preventDefault();
                onApplyScionReference?.(reference);
              }}
            >
              <span>{reference.label}</span>
              <span className="conversation-preview">{reference.repository}</span>
            </button>
          ))}
        </div>
      ) : fileScope ? (
        fileMentions.picker
      ) : mentionCandidates.length > 0 ? (
        <MentionPicker users={mentionCandidates} activeIndex={mentionIndex} t={t} onSelect={onApplyMention} />
      ) : null}
      {!textOnly &&
      managerProfile &&
      providerNeedsAuth(managerProfile.provider) &&
      authStatuses[managerProvider]?.authenticated === false ? (
        <CLIProxyAuthControl
          provider={managerProfile.provider}
          t={t}
          status={authStatuses[managerProvider]}
          busy={authBusyProvider === managerProvider}
          onLogin={onProviderLogin}
        />
      ) : null}
      {statusSlot}
      {workingParticipants.length > 0 ? (
        <ComposerWorkingIndicator
          participants={workingParticipants}
          hideContextUsage={hideWorkingContextUsage}
          t={t}
          onAction={onWorkingAction}
          onStop={onStopWorkingTurn}
        />
      ) : null}
      <ComposerDraftSaveNotice
        onRetry={onRetrySaveDraft}
        onDismiss={
          onDismissDraftSaveError &&
          (() => {
            onDismissDraftSaveError();
            editorRef.current?.focus({ preventScroll: true });
          })
        }
        t={t}
      />
      <div
        ref={composerBoxRef}
        className={`composer-box ${conversationComposerStyles["composer-box"]}`}
        onDragOver={(event) => {
          if (!dataTransferHasFiles(event.dataTransfer)) {
            return;
          }
          event.preventDefault();
          event.dataTransfer.dropEffect = interactionDisabled || !onAddAttachments ? "none" : "copy";
        }}
        onDrop={(event) => {
          const files = filesFromDataTransfer(event.dataTransfer);
          if (files.length === 0) {
            return;
          }
          event.preventDefault();
          handleFiles(files);
        }}
      >
        <AttachmentDraftStrip
          drafts={attachmentDrafts}
          progress={sendProgress}
          status={sendStatus === "sending" ? "uploading" : sendStatus === "failed" ? "failed" : "idle"}
          t={t}
          onPreviewAttachment={onPreviewAttachment}
          onRemove={onRemoveAttachment}
        />
        {quoteChips && onRemoveQuote ? <ComposerQuoteChips chips={quoteChips} onRemove={onRemoveQuote} t={t} /> : null}
        {resourcePicker.pickerProps ? (
          <ConversationResourcePicker
            key={`${resourceAgentID}:${resourcePicker.pickerProps.kind}`}
            {...resourcePicker.pickerProps}
            t={t}
          />
        ) : null}
        <div className={conversationComposerStyles["composer-editor-wrap"]} hidden={resourcePicker.active}>
          {draftSegments.length === 0 ? (
            <div className="composer-placeholder" aria-hidden="true">
              {composerDisabled ? composerDisabledReason || t("profileIncomplete") : placeholder}
            </div>
          ) : null}
          <div
            ref={editorRef}
            className={`${composerTokenStyles.editor} composer-editor ${conversationComposerStyles["composer-editor"]} ${interactionDisabled ? "disabled" : ""}`}
            contentEditable={interactionDisabled ? "false" : "true"}
            tabIndex={interactionDisabled ? -1 : 0}
            suppressContentEditableWarning={true}
            role="textbox"
            aria-multiline="true"
            aria-label={placeholder}
            aria-describedby={composerHelpId}
            aria-disabled={interactionDisabled}
            onInput={sync}
            onClick={(event) => {
              if (!interactionDisabled) removeComposerResourceToken(event.currentTarget, event.target);
              sync();
            }}
            onKeyDown={(event) => {
              if (event.target instanceof Element && event.target.closest("[data-composer-resource-remove], [data-composer-scion-reference-remove]")) return;
              if (!fileMentions.handleKeyDown(event)) onComposerKeyDown(event, speechActive);
            }}
            onCompositionStart={onComposerCompositionStart}
            onCompositionEnd={onComposerCompositionEnd}
            onKeyUp={sync}
            onPaste={(event) => {
              const files = filesFromDataTransfer(event.clipboardData);
              const pasted = event.clipboardData?.getData("text/plain") ?? "";
              if (files.length > 0) {
                event.preventDefault();
                handleFiles(files);
                if (!pasted) {
                  return;
                }
              } else {
                event.preventDefault();
              }
              const segments = normalizeTextMentions([{ type: "text", text: pasted }], mentionableUsersByName);
              if (segments.some((segment) => segment.type === "mention")) {
                insertComposerSegmentsAtSelection(segments);
              } else {
                insertPlainTextAtSelection(pasted);
              }
              sync();
            }}
          />
        </div>
        {!resourcePicker.active && actionSuggestions.length > 0 ? (
          <div className={conversationComposerStyles["composer-action-suggestions"]} aria-label={t("suggestedActions")}>
            <span>{t("suggestedActions")}</span>
            {actionSuggestions.map((suggestion) => (
              <button
                key={suggestion.name}
                type="button"
                className={conversationComposerStyles["composer-action-suggestion"]}
                disabled={suggestion.disabled}
                title={slashCommandDisplayDescription(suggestion.name, suggestion.description, t)}
                onClick={() => onApplySlashCandidate(suggestion.name)}
              >
                /{slashCommandLabel(suggestion.name, t)}
                {suggestion.disabled ? ` (${t("slashManagerOnly")})` : ""}
              </button>
            ))}
            <small>{t("suggestedActionsOnly")}</small>
          </div>
        ) : null}
        <div
          ref={composerRowRef}
          className={
            textOnly
              ? `${conversationComposerStyles["composer-toolbar"]} ${conversationComposerStyles["composer-toolbar-text-only"]}`
              : conversationComposerStyles["composer-toolbar"]
          }
        >
          {!textOnly || onAddAttachments ? (
            <>
              <ComposerAddMenu
                resourcesDisabled={speechActive}
                onOpenResourcePicker={resourcePicker.open}
                disabled={interactionDisabled || !onAddAttachments}
                t={t}
                onAddFiles={() => fileInputRef.current?.click()}
              />
              <input
                ref={fileInputRef}
                className="sr-only"
                type="file"
                multiple
                aria-label={t("addAttachment")}
                disabled={interactionDisabled || !onAddAttachments}
                onChange={(event) => {
                  handleFiles(Array.from(event.currentTarget.files || []));
                  event.currentTarget.value = "";
                }}
              />
            </>
          ) : null}
          {toolbar}
          <span id={composerHelpId} className="sr-only">
            {t("composerTip")}
          </span>
          <div className={conversationComposerStyles["composer-toolbar-actions"]}>
            {steerNotice ? (
              <span className={conversationComposerStyles["composer-send-state"]} role="status" aria-live="polite">
                {steerNotice}
              </span>
            ) : null}
            {isSending ? (
              <span className={conversationComposerStyles["composer-send-state"]} role="status" aria-live="polite">
                {attachmentDrafts.length > 0
                  ? t("sendingWithProgress", { progress: Math.round(sendProgress) })
                  : t("sending")}
              </span>
            ) : null}
            {sendStatus === "failed" && onRetrySend ? (
              <Tooltip content={t("retrySend")}>
                <Button
                  aria-label={t("retrySend")}
                  className="composer-retry-button"
                  iconOnly
                  size="sm"
                  variant="tertiaryGray"
                  onClick={onRetrySend}
                >
                  <RotateCcw aria-hidden="true" size={16} />
                </Button>
              </Tooltip>
            ) : null}
            {canSteer ? (
              <Tooltip content={t("steerCurrentTurn")}>
                <Button
                  aria-label={t("steerCurrentTurn")}
                  className="composer-steer-button"
                  iconOnly
                  size="sm"
                  variant="tertiaryGray"
                  onClick={() => onSteerMessage?.()}
                >
                  <Navigation aria-hidden="true" size={15} />
                </Button>
              </Tooltip>
            ) : null}
            {onClearDraft && (draftSegments.length > 0 || attachmentDrafts.length > 0 || removedAttachmentCount > 0) ? (
              <Tooltip content={t("clearDraft")}>
                <Button
                  aria-label={t("clearDraft")}
                  iconOnly
                  size="sm"
                  variant="tertiaryGray"
                  disabled={isSending}
                  onClick={onClearDraft}
                >
                  <Eraser aria-hidden="true" size={16} />
                </Button>
              </Tooltip>
            ) : null}
            {!textOnly && speechRoomID && resourceAgentID ? (
              <ComposerSpeech
                key={JSON.stringify([speechRoomID, resourceAgentID])}
                onActiveChange={setSpeechActive}
                agentID={resourceAgentID}
                disabled={interactionDisabled || resourcePicker.active}
                onInsert={(text) => {
                  const editor = editorRef.current;
                  if (!editor) return;
                  placeCaretAtEnd(editor);
                  insertPlainTextAtSelection(`${editor.textContent?.trim() ? "\n" : ""}${text}`);
                  sync();
                }}
                t={t}
              />
            ) : null}
            <Tooltip content={actionTooltip} contentProps={{ side: "top" }}>
              <span>
                <Button
                  variant={stopping ? "danger" : "primary"}
                  className={`composer-send-button ${conversationSendButtonStyles["composer-send-button"]}`}
                  aria-label={sendLabel}
                  disabled={isSending ? !onStopSend : stopTarget ? stopBusy : sendDisabled}
                  iconOnly
                  size="sm"
                  onClick={isSending ? onStopSend : stopTarget ? () => onStopWorkingTurn?.(stopTarget) : onSendMessage}
                >
                  {stopping ? (
                    <Square aria-hidden="true" size={14} fill="currentColor" />
                  ) : (
                    <ArrowUp aria-hidden="true" size={17} strokeWidth={1.5} />
                  )}
                </Button>
              </span>
            </Tooltip>
          </div>
        </div>
      </div>
      {removedAttachmentCount > 0 && onUndoRemoveAttachment ? (
        <div className={conversationComposerStyles["composer-feedback-row"]} role="status">
          <span>
            {removedAttachmentCount === 1
              ? t("attachmentRemoved", { name: removedAttachmentName })
              : t("attachmentsRemoved", { count: removedAttachmentCount })}
          </span>
          <Button size="sm" variant="secondaryGray" onClick={onUndoRemoveAttachment}>
            <Undo2 aria-hidden="true" size={14} />
            {t("undo")}
          </Button>
        </div>
      ) : null}
      {composerError || sendError ? (
        <DismissibleInlineError
          className={"composer-error"}
          messageKey={sendError || composerError}
          closeLabel={t("close")}
        >
          <span role="alert">{sendError || composerError}</span>
        </DismissibleInlineError>
      ) : null}
    </footer>
  );
});

function ComposerWorkingIndicator({
  hideContextUsage,
  participants,
  t,
  onAction,
  onStop,
}: {
  participants: readonly ConversationWorkingParticipant[];
  hideContextUsage?: boolean;
  t: TranslateFn;
  onAction?: (participant?: ConversationWorkingParticipant) => void;
  onStop?: (participant: ConversationWorkingParticipant) => VoidOrPromise;
}) {
  return (
    <div className="composer-working">
      <div className={workingTurnStyles["composer-working-status"]} role="status" aria-live="polite">
        {participants.map((participant) => (
          <WorkingTurnStatus
            key={participant.leaseID || participant.id || participant.name}
            participant={participant}
            hideContextUsage={hideContextUsage}
            showOutputRate
            t={t}
            onAction={onAction}
            onStop={onStop}
          />
        ))}
      </div>
    </div>
  );
}
