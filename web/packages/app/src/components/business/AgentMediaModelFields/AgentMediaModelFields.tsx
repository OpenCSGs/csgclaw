import { ModelPicker } from "@/components/business/AgentModelFields";
import { ModelOptionLabel } from "@/components/business/ProfileControls";
import { Field, Select, Tooltip } from "@/components/ui";
import type { AgentDraft } from "@/models/agents";
import type { TranslateFn } from "@/models/conversations";
import { modelProviderAvatarPath, type ModelProviderSelectOption } from "@/models/modelProviders";
import capabilityUnknownIcon from "./assets/capability-unknown.svg";
import imageToImageIcon from "./assets/image-to-image.svg";
import textToImageIcon from "./assets/text-to-image.svg";
import styles from "./AgentMediaModelFields.module.css";

export type AgentMediaKind = "image" | "video" | "speech";

const kindCopy = {
  image: {
    provider: "profileImageModelProvider",
    model: "profileImageModel",
    help: "profileImageModelHelp",
    empty: "profileImageModelEmpty",
  },
  video: {
    provider: "profileVideoModelProvider",
    model: "profileVideoModel",
    help: "profileVideoModelHelp",
    empty: "profileVideoModelEmpty",
  },
  speech: {
    provider: "profileSpeechModelProvider",
    model: "profileSpeechModel",
    help: "profileSpeechModelHelp",
    empty: "profileSpeechModelEmpty",
  },
} as const satisfies Record<AgentMediaKind, { provider: string; model: string; help: string; empty: string }>;

function ImageCapabilityBadge({ icon, label, description }: { icon: string; label: string; description: string }) {
  return (
    <>
      {" "}
      <Tooltip disableHoverableContent content={description} contentProps={{ side: "top", sideOffset: 6 }}>
        <span className={styles.capabilityBadge}>
          <span className={styles.capabilityIcon} aria-hidden="true">
            <img src={icon} alt="" />
          </span>
          <span aria-hidden="true">{label}</span>
          <span className="sr-only">{description}</span>
        </span>
      </Tooltip>
    </>
  );
}

type MediaChoice = { provider_id: string; model_id: string };

function patchForKind(kind: AgentMediaKind, choice: MediaChoice | null): Partial<AgentDraft> {
  if (kind === "image") return { image_generation: choice };
  if (kind === "video") return { video_generation: choice };
  return { speech_recognition: choice };
}

function configForKind(draft: AgentDraft, kind: AgentMediaKind): MediaChoice | null | undefined {
  if (kind === "image") return draft.image_generation;
  if (kind === "video") return draft.video_generation;
  return draft.speech_recognition;
}

export function AgentMediaModelFields({
  kind,
  draft,
  providerOptions,
  updateDraft,
  busy = false,
  t,
}: {
  kind: AgentMediaKind;
  draft: AgentDraft;
  providerOptions: readonly ModelProviderSelectOption[];
  updateDraft: (patch: Partial<AgentDraft>) => void;
  busy?: boolean;
  t: TranslateFn;
}) {
  const copy = kindCopy[kind];
  const modelsKey = kind === "image" ? "imageModels" : kind === "video" ? "videoModels" : "speechModels";
  const config = configForKind(draft, kind);
  const providerID = config?.provider_id || "";
  const modelID = config?.model_id || "";
  const providers = providerOptions.filter((provider) => !provider.disabled && (provider[modelsKey]?.length ?? 0) > 0);
  const selectedProvider = providers.find((provider) => provider.id === providerID);
  const models = selectedProvider?.[modelsKey] ?? [];
  const providerLabel = providerID ? (
    <ModelOptionLabel
      avatar={selectedProvider?.avatar || modelProviderAvatarPath(providerID)}
      model={selectedProvider?.displayName || providerID}
    />
  ) : undefined;
  const pick = (provider: ModelProviderSelectOption | undefined) => {
    const providerModels = provider?.[modelsKey] ?? [];
    updateDraft(
      patchForKind(
        kind,
        provider && providerModels.length ? { provider_id: provider.id, model_id: providerModels[0] } : null,
      ),
    );
  };

  return (
    <div className={styles.group}>
      <Field label={t(copy.provider)}>
        <Select
          disabled={busy}
          value={providerID}
          selectedLabel={providerLabel}
          onValueChange={(value) => pick(providers.find((option) => option.id === value))}
          triggerProps={{ "aria-label": t(copy.provider) }}
          options={[
            { value: "", label: t("modelDefaultNone") },
            ...providers.map((provider) => ({
              value: provider.id,
              disabled: provider.disabled,
              label: <ModelOptionLabel avatar={provider.avatar} model={provider.displayName} />,
              textValue: provider.displayName,
            })),
          ]}
        />
      </Field>
      <Field label={t(copy.model)}>
        <ModelPicker
          value={modelID}
          models={models}
          renderOptionLabel={
            kind === "image"
              ? (model) => {
                  const capabilities = selectedProvider?.imageMetadata?.[model];
                  return (
                    <span className={styles.imageModelOption}>
                      <ModelOptionLabel model={model} showAvatar={false} />{" "}
                      <span className={styles.capabilityBadges}>
                        {!capabilities && (
                          <ImageCapabilityBadge
                            icon={capabilityUnknownIcon}
                            label={t("profileImageCapabilityUnknownShort")}
                            description={t("profileImageCapabilityUnknown")}
                          />
                        )}
                        {capabilities?.textToImage && (
                          <ImageCapabilityBadge
                            icon={textToImageIcon}
                            label={t("profileImageCapabilityTextShort")}
                            description={t("profileImageCapabilityText")}
                          />
                        )}
                        {capabilities?.imageToImage && (
                          <ImageCapabilityBadge
                            icon={imageToImageIcon}
                            label={t("profileImageCapabilityReferenceShort")}
                            description={t("profileImageCapabilityReference")}
                          />
                        )}
                      </span>
                    </span>
                  );
                }
              : undefined
          }
          disabled={busy || selectedProvider?.disabled || !providerID || !models.length}
          label={t(copy.model)}
          unavailableLabel={t(kind === "image" ? "profileImageModelUnavailable" : "modelDefaultUnavailable", {
            model: modelID,
          })}
          placeholder={t(models.length ? "profileSelectModel" : "modelDefaultNone")}
          onChange={(value) =>
            updateDraft(patchForKind(kind, value ? { provider_id: providerID, model_id: value } : null))
          }
          t={t}
        />
      </Field>
      <div className={styles.help}>
        <small>{t(copy.help)}</small>
        {!providers.length ? <small>{t(copy.empty)}</small> : null}
      </div>
    </div>
  );
}
