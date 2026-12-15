import { useEffect, useState } from "react";
import { Bot, Image, Mic, Video } from "lucide-react";
import { fetchAgentProfileDefaults, updateAgentProfileDefaults } from "@/api/agents";
import { localizeAPIError } from "@/shared/i18n";
import { Button, Field, Select } from "@/components/ui";
import { ModelOptionLabel } from "@/components/business/ProfileControls";
import type { AgentProfileLike } from "@/models/agents";
import { modelQuotaRemainingLabel } from "@/models/modelProviderBalance";
import type { TranslateFn } from "@/models/conversations";
import {
  modelProviderAvatarPath,
  isRecommendedOpenCSGModel,
  modelIDsForPicker,
  modelPickerHint,
  modelPickerLabel,
  modelPickerValue,
  type ModelProviderCatalog,
} from "@/models/modelProviders";
import styles from "./DefaultModelSettings.module.css";

type Defaults = Pick<
  AgentProfileLike,
  "model_provider_id" | "model_id" | "image_generation" | "video_generation" | "speech_recognition"
>;
const kinds = ["agent", "image", "video", "speech"] as const;
const icons = { agent: Bot, image: Image, video: Video, speech: Mic };
const labels = {
  agent: "modelDefaultAgent",
  image: "modelDefaultImage",
  video: "modelDefaultVideo",
  speech: "modelDefaultSpeech",
} as const;
const mediaFields = { image: "image_generation", video: "video_generation", speech: "speech_recognition" } as const;
const mediaModels = { image: "imageModels", video: "videoModels", speech: "speechModels" } as const;
const encode = (provider: string, model: string) => JSON.stringify([provider, model]);

export function DefaultModelSettings({ catalog, t }: { catalog: ModelProviderCatalog | null; t: TranslateFn }) {
  const [defaults, setDefaults] = useState<Defaults | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const busy = loading || saving;
  const [error, setError] = useState("");
  const [loadError, setLoadError] = useState("");
  const displayedError = error || loadError;
  const [reload, setReload] = useState(0);
  useEffect(() => {
    if (saving) return;
    let active = true;
    setLoading(true);
    void fetchAgentProfileDefaults()
      .then((result) => {
        if (active) {
          setDefaults(result);
          setLoadError("");
        }
      })
      .catch((cause) => {
        if (active) setLoadError(localizeAPIError(cause, t, t("modelDefaultsLoadFailed")));
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [catalog, reload, saving, t]);

  async function choose(kind: (typeof kinds)[number], value: string) {
    if (!defaults) return;
    const [providerID, modelID] = value ? (JSON.parse(value) as [string, string]) : ["", ""];
    setSaving(true);
    setError("");
    try {
      setDefaults(await updateAgentProfileDefaults({ kind, provider_id: providerID, model_id: modelID }));
    } catch (cause) {
      setError(localizeAPIError(cause, t, t("modelDefaultsSaveFailed")));
    } finally {
      setSaving(false);
    }
  }

  return (
    <section className={styles.panel} aria-label={t("modelDefaultsTitle")} aria-busy={busy}>
      <div className={styles.heading}>
        <h2>{t("modelDefaultsTitle")}</h2>
        <p>{t("modelDefaultsHelp")}</p>
      </div>
      {kinds.map((kind) => {
        const Icon = icons[kind];
        const ref =
          kind === "agent"
            ? { provider_id: defaults?.model_provider_id, model_id: defaults?.model_id }
            : defaults?.[mediaFields[kind]];
        const selectedProvider = catalog?.providers.find((provider) => provider.id === ref?.provider_id);
        const value =
          ref?.provider_id && ref.model_id
            ? encode(
                ref.provider_id,
                kind === "agent" ? modelPickerValue(selectedProvider, ref.model_id) : ref.model_id,
              )
            : "";
        const options = (catalog?.providers ?? [])
          .filter((provider) => provider.status === "connected")
          .flatMap((provider) => {
            const models =
              kind === "agent"
                ? modelIDsForPicker(
                    provider,
                    provider.models.filter(
                      (model) =>
                        !provider.imageModels?.includes(model) &&
                        !provider.videoModels?.includes(model) &&
                        !provider.speechModels?.includes(model),
                    ),
                  )
                : (provider[mediaModels[kind]] ?? []);
            return models.map((model) => {
              const isAgent = kind === "agent";
              const label = isAgent ? modelPickerLabel(t, provider.id, model, provider.openCSGGateway) : model;
              const tooltip = isAgent ? modelPickerHint(t, provider.id, model, provider.openCSGGateway) : undefined;
              return {
                value: encode(provider.id, model),
                label: (
                  <ModelOptionLabel
                    avatar={modelProviderAvatarPath(provider)}
                    model={label}
                    title={tooltip ? "" : undefined}
                    badge={modelQuotaRemainingLabel(provider.modelQuotas?.get(model), t)}
                    qualifier={
                      isAgent && isRecommendedOpenCSGModel(provider, model) ? t("modelRecommended") : undefined
                    }
                    provider={provider.display_name}
                  />
                ),
                textValue: `${provider.display_name} / ${label}`,
                tooltip,
              };
            });
          });
        const savedModel = ref?.model_id;
        const unavailableLabel =
          value && savedModel && !options.some((option) => option.value === value)
            ? t("modelDefaultUnavailable", {
                model:
                  kind === "agent"
                    ? modelPickerLabel(t, ref?.provider_id ?? "", savedModel, selectedProvider?.openCSGGateway)
                    : savedModel,
              })
            : undefined;
        return (
          <Field
            key={kind}
            className={styles.row}
            label={
              <span className={styles.label}>
                <Icon size={16} aria-hidden="true" />
                {t(labels[kind])}
              </span>
            }
          >
            <Select
              value={value}
              selectedLabel={unavailableLabel ? <ModelOptionLabel model={unavailableLabel} /> : undefined}
              disabled={busy || !defaults}
              options={[
                { value: "", label: t("modelDefaultNone") },
                ...(unavailableLabel ? [{ value, label: unavailableLabel, disabled: true }] : []),
                ...options,
              ]}
              triggerProps={{ "aria-label": t(labels[kind]) }}
              onValueChange={(value) => void choose(kind, value)}
            />
          </Field>
        );
      })}
      {displayedError ? (
        <div className={styles.error} role="alert">
          {displayedError}
          <Button
            size="sm"
            variant="tertiaryGray"
            disabled={busy}
            onClick={() => {
              setError("");
              setReload((value) => value + 1);
            }}
          >
            {t("retry")}
          </Button>
        </div>
      ) : null}
    </section>
  );
}
