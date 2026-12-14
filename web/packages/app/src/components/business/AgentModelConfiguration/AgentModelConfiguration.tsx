import { useState } from "react";
import { Field, SegmentedControl, Switch } from "@/components/ui";
import { AgentModelFields, type AgentModelFieldsProps } from "@/components/business/AgentModelFields";
import { AgentMediaModelFields } from "@/components/business/AgentMediaModelFields";
import { ReasoningControls } from "@/components/business/ProfileControls";
import { modelReasoningEfforts } from "@/models/modelProviders";
import type { AgentDraft } from "@/models/agents";
import styles from "./AgentModelConfiguration.module.css";

type AgentModelConfigurationProps = AgentModelFieldsProps & {
  draft: AgentDraft;
};

const modelGroupLabels = {
  conversation: "profileConversationModelGroup",
  image: "profileImageModelGroup",
  video: "profileVideoModelGroup",
  speech: "profileSpeechModelGroup",
} as const;

const modelGroups = ["conversation", "image", "video", "speech"] as const;
type ModelGroup = (typeof modelGroups)[number];

export function AgentModelConfiguration({ draft, ...props }: AgentModelConfigurationProps) {
  const { providerOptions, onPatch, busy, t } = props;
  const [group, setGroup] = useState<ModelGroup>("conversation");
  const selections = {
    conversation: { provider_id: props.providerID, model_id: props.modelID },
    image: draft.image_generation,
    video: draft.video_generation,
    speech: draft.speech_recognition,
  };
  return (
    <div className={`${styles.root} agent-model-config-grid`}>
      <SegmentedControl
        className={styles.groups}
        label={t("profileModelSection")}
        value={group}
        onChange={setGroup}
        options={modelGroups.map((value) => {
          const selection = selections[value];
          return {
            value,
            label: (
              <span
                className={styles.groupLabel}
                data-configured={Boolean(selection?.provider_id && selection.model_id)}
              >
                {t(modelGroupLabels[value])}
              </span>
            ),
          };
        })}
      />
      <fieldset hidden={group !== "conversation"} aria-label={t("profileConversationModelGroup")}>
        <div className={styles.fields}>
          <AgentModelFields
            {...props}
            autoProfile={draft.auto_profile}
            onPatch={(patch) => {
              const changedModel =
                (patch.model_id !== undefined && patch.model_id !== props.modelID) ||
                (patch.model_provider_id !== undefined && patch.model_provider_id !== props.providerID);
              onPatch(changedModel ? { ...patch, reasoning_effort: "auto" } : patch);
            }}
          />
          <ReasoningControls
            value={draft.reasoning_effort}
            supportedEfforts={modelReasoningEfforts(providerOptions, props.providerID, props.modelID)}
            onChange={(value) => onPatch({ reasoning_effort: value })}
            t={t}
          />
          <Field label={t("profileFastMode")} className="agent-fast-mode-field">
            <div className={styles.fastMode}>
              <Switch
                size="sm"
                checked={draft.enable_fast_mode}
                aria-label={t("profileFastMode")}
                onCheckedChange={(enable_fast_mode) => onPatch({ enable_fast_mode })}
              />
              <small>{t("profileFastModeHelp")}</small>
            </div>
          </Field>
        </div>
        <p className={styles.hint}>{t("profileConversationModelSettingsHelp")}</p>
      </fieldset>
      {group !== "conversation" && (
        <fieldset aria-label={t(modelGroupLabels[group])}>
          <AgentMediaModelFields
            kind={group}
            draft={draft}
            providerOptions={providerOptions}
            updateDraft={onPatch}
            busy={busy}
            t={t}
          />
        </fieldset>
      )}
    </div>
  );
}
