import {
  InlineError,
  Button,
  Checkbox,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogCloseButton,
  DialogBody,
  DialogFooter,
  Field,
  TextInput,
  TextArea,
} from "@/components/ui";
import { useEffect, useId, useRef } from "react";
import { CreationExitDialog } from "../CreationExitDialog";
import { useCreationExit, type CreationDraftExit } from "../useCreationExit";
import styles from "./CreateTeamModal.module.css";
import { toggleSelection } from "@/shared/lib/collections";
import type { AgentLike } from "@/models/agents";
import type { TranslateFn } from "@/models/conversations";
import type { Dispatch, SetStateAction } from "react";

type CreateTeamModalProps = {
  t: TranslateFn;
  candidates: AgentLike[];
  mode?: "create" | "edit";
  lockedTeamMemberIDs?: string[];
  teamDescription: string;
  onTeamDescriptionChange: (value: string) => void;
  teamTitle: string;
  onTeamTitleChange: (value: string) => void;
  teamMemberIDs: string[];
  onTeamMemberIDsChange: Dispatch<SetStateAction<string[]>>;
  submitError: string;
  teamActionBusy: boolean;
  onClose: () => void;
  draftExit?: CreationDraftExit;
  onCreate: () => Promise<void>;
};

export function CreateTeamModal({
  t,
  candidates,
  mode = "create",
  lockedTeamMemberIDs = [],
  teamTitle,
  teamDescription,
  onTeamDescriptionChange,
  onTeamTitleChange,
  teamMemberIDs,
  onTeamMemberIDsChange,
  submitError,
  teamActionBusy,
  onClose,
  draftExit,
  onCreate,
}: CreateTeamModalProps) {
  const membersLabelId = useId();
  const nameInputRef = useRef<HTMLInputElement>(null);
  const submitErrorRef = useRef<HTMLDivElement>(null);
  const editing = mode === "edit";
  const creationExit = useCreationExit(teamActionBusy, draftExit);

  useEffect(() => {
    if (submitError) {
      submitErrorRef.current?.scrollIntoView?.({ block: "nearest" });
    }
  }, [submitError]);
  const close = () => creationExit.requestExit(onClose);
  const candidateIDs = candidates.map((item) => item.id).filter((id): id is string => Boolean(id));
  const selectableCandidateIDs = candidateIDs.filter((id) => !lockedTeamMemberIDs.includes(id));
  const isMemberSelected = (id: string) => lockedTeamMemberIDs.includes(id) || teamMemberIDs.includes(id);
  const allCandidatesSelected = candidateIDs.length > 0 && candidateIDs.every(isMemberSelected);
  const selectedMemberCount = candidateIDs.filter(isMemberSelected).length;

  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent
        scrollBody
        overlayClassName={styles.backdrop}
        aria-modal="true"
        onCloseAutoFocus={creationExit.restoreOpener}
        onFocusCapture={creationExit.rememberEditingFocus}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          nameInputRef.current?.focus();
        }}
      >
        <DialogHeader>
          <div>
            <DialogTitle>{editing ? t("teamEdit") : t("teamCreate")}</DialogTitle>
            <DialogDescription>{editing ? t("teamEditSubtitle") : t("teamMembersSubtitle")}</DialogDescription>
          </div>
          <DialogCloseButton
            className={styles.close}
            label={t("close")}
            variant="tertiaryGray"
            size="sm"
            disabled={teamActionBusy}
          />
        </DialogHeader>
        <DialogBody
          className={[styles.body, candidates.length <= 1 ? styles.compact : "", submitError ? styles.withError : ""]
            .filter(Boolean)
            .join(" ")}
        >
          <Field label={t("teamNameLabel")} required>
            <TextInput
              ref={nameInputRef}
              value={teamTitle}
              disabled={teamActionBusy}
              onChange={(event) => onTeamTitleChange(event.currentTarget.value)}
              placeholder={t("teamNamePlaceholder")}
            />
          </Field>

          <Field label={t("teamDescriptionLabel")}>
            <TextArea
              value={teamDescription}
              disabled={teamActionBusy}
              rows={3}
              onChange={(event) => onTeamDescriptionChange(event.currentTarget.value)}
              placeholder={t("teamDescriptionPlaceholder")}
            />
          </Field>

          <div className={styles.memberField} role="group" aria-labelledby={membersLabelId}>
            <span id={membersLabelId}>{t("teamMembersLabel")}</span>
            <div className={`selection-list ${styles["selection-list"]}`}>
              {candidates.length ? (
                <>
                  <label
                    className={`selection-item ${styles["selection-item"]} selection-all-item ${styles["selection-all-item"]}`}
                    htmlFor="team-member-all"
                  >
                    <Checkbox
                      id="team-member-all"
                      checked={allCandidatesSelected}
                      disabled={teamActionBusy || selectableCandidateIDs.length === 0}
                      onCheckedChange={() => {
                        onTeamMemberIDsChange((current) => {
                          const allSelected = candidateIDs.every(
                            (id) => lockedTeamMemberIDs.includes(id) || current.includes(id),
                          );
                          return allSelected
                            ? current.filter((id) => !selectableCandidateIDs.includes(id))
                            : Array.from(new Set([...current, ...selectableCandidateIDs]));
                        });
                      }}
                    />
                    <span>{t("allMembers")}</span>
                    <small>
                      {selectedMemberCount}/{candidateIDs.length}
                    </small>
                  </label>
                  {candidates.map((item) => {
                    const itemID = item.id || "";
                    const memberLocked = itemID ? lockedTeamMemberIDs.includes(itemID) : false;
                    const checkboxID = teamMemberCheckboxID(itemID || item.name);
                    return (
                      <label
                        key={itemID || item.name}
                        className={`selection-item ${styles["selection-item"]}`}
                        htmlFor={checkboxID}
                      >
                        <Checkbox
                          id={checkboxID}
                          checked={itemID ? memberLocked || teamMemberIDs.includes(itemID) : false}
                          disabled={teamActionBusy || !itemID || memberLocked}
                          onCheckedChange={() =>
                            itemID ? onTeamMemberIDsChange((current) => toggleSelection(current, itemID)) : undefined
                          }
                        />
                        <span>{item.display_name || item.name || itemID}</span>
                        <small>{item.role === "manager" ? t("managerRoleBadge") : item.role || "-"}</small>
                      </label>
                    );
                  })}
                </>
              ) : (
                <div className={`selection-empty ${styles["selection-empty"]}`}>{t("teamNoMembersHint")}</div>
              )}
            </div>
          </div>

          {submitError ? (
            <div ref={submitErrorRef} className={styles.submitError}>
              <InlineError role="alert">{submitError}</InlineError>
            </div>
          ) : null}
        </DialogBody>

        <DialogFooter>
          <Button variant="secondaryGray" size="md" onClick={close} disabled={teamActionBusy}>
            {t("cancel")}
          </Button>
          <Button
            variant="primary"
            size="md"
            loading={teamActionBusy}
            loadingLabel={t("teamSaving")}
            disabled={teamActionBusy || (!editing && teamMemberIDs.length === 0)}
            onClick={onCreate}
          >
            {editing ? t("save") : t("teamCreate")}
          </Button>
        </DialogFooter>
      </DialogContent>
      <CreationExitDialog t={t} {...creationExit.confirmation} />
    </DialogRoot>
  );
}

function teamMemberCheckboxID(value: string | null | undefined): string {
  return `team-member-${String(value || "unknown").replace(/[^a-zA-Z0-9_-]+/g, "-")}`;
}
