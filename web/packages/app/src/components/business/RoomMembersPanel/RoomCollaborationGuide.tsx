import { useState } from "react";
import { Button, Field, InlineError, TextArea } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import styles from "./RoomMembersPanel.module.css";

export function RoomCollaborationGuide({
  guide,
  defaultGuide,
  onSave,
  t,
}: {
  guide: string;
  defaultGuide?: string;
  onSave?: (guide: string) => Promise<void>;
  t: TranslateFn;
}) {
  const [draft, setDraft] = useState<string | undefined>();
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState<"saved" | "error">();
  const isCoordinatorGuide = defaultGuide !== undefined;
  const savedValue = guide || defaultGuide || "";
  const value = draft ?? savedValue;
  const dirty = value.trim() !== savedValue;

  async function save() {
    if (!onSave || saving || !dirty) return;
    setSaving(true);
    setStatus(undefined);
    try {
      const normalized = value.trim();
      await onSave(normalized === defaultGuide ? "" : normalized);
      setDraft(undefined);
      setStatus("saved");
    } catch {
      setStatus("error");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className={styles.guide}>
      <Field
        label={isCoordinatorGuide ? undefined : t("teamGuideTab")}
        hint={t(isCoordinatorGuide ? "scionLeaderInstructionsHint" : "roomGuideDescription")}
      >
        <TextArea
          aria-label={isCoordinatorGuide ? t("scionLeaderInstructions") : undefined}
          rows={isCoordinatorGuide ? 11 : 8}
          value={value}
          readOnly={!onSave || saving}
          onChange={(event) => {
            setDraft(event.target.value);
            setStatus(undefined);
          }}
        />
      </Field>
      {status === "error" && (
        <InlineError role="alert">
          {t(isCoordinatorGuide ? "scionLeaderInstructionsSaveFailed" : "roomGuideSaveFailed")}
        </InlineError>
      )}
      {status === "saved" && (
        <p role="status" className={styles.hint}>
          {t(isCoordinatorGuide ? "scionLeaderInstructionsSaved" : "roomGuideSaved")}
        </p>
      )}
      {onSave && (
        <div className={styles.guideActions}>
          {isCoordinatorGuide && (
            <Button
              size="sm"
              variant="secondaryGray"
              disabled={saving || value === defaultGuide}
              onClick={() => {
                setDraft(defaultGuide);
                setStatus(undefined);
              }}
            >
              {t("scionLeaderInstructionsReset")}
            </Button>
          )}
          <Button variant="primary" size="sm" disabled={!dirty || saving} loading={saving} onClick={() => void save()}>
            {t("save")}
          </Button>
        </div>
      )}
    </div>
  );
}
