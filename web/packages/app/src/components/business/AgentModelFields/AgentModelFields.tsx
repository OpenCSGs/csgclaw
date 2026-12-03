import type { ReactNode } from "react";
import { Field, Select } from "@/components/ui";
import { ModelProviderBalanceBadge } from "@/components/business/ModelProviderBalanceBadge";
import { ModelOptionLabel } from "@/components/business/ProfileControls";
import {
  MODEL_PROVIDER_IDS,
  OPENCSG_AUTO_MODEL_ID,
  defaultModelIDForProvider,
  providerNameForProviderID,
  type modelProviderSelectOptionsFromCatalog,
} from "@/models/modelProviders";
import type { AgentDraft } from "@/models/agents";
import type { TranslateFn } from "@/models/conversations";
import { ConnectedModelPicker } from "@/components/business/ConnectedModelPicker";

export type AgentModelFieldsProps = {
  providerOptions: Readonly<ReturnType<typeof modelProviderSelectOptionsFromCatalog>>;
  providerID: string;
  modelID: string;
  autoProfile?: string;
  models: readonly string[];
  busy?: boolean;
  deferModelSelection?: boolean;
  modelHint?: ReactNode;
  modelSaveError?: string;
  onPatch: (patch: Partial<AgentDraft>) => void;
  onRequireOpenCSGAuth: () => boolean;
  t: TranslateFn;
};

export function AgentModelFields({
  providerOptions,
  providerID,
  modelID,
  autoProfile,
  models,
  busy = false,
  deferModelSelection = false,
  modelHint,
  modelSaveError,
  onPatch,
  onRequireOpenCSGAuth,
  t,
}: AgentModelFieldsProps) {
  providerOptions = providerOptions.filter(
    (option) =>
      !option.disabled &&
      ((deferModelSelection && (option.id === providerID || option.models.length === 0)) ||
        option.models.some((model) => !option.imageModels?.includes(model) && !option.videoModels?.includes(model))),
  );
  const selectedProvider = providerOptions.find((option) => option.id === providerID);
  const openCSG = providerID === MODEL_PROVIDER_IDS.OpenCSG || selectedProvider?.openCSGGateway;
  const pickerModelID = openCSG && modelID === OPENCSG_AUTO_MODEL_ID && autoProfile ? `auto:${autoProfile}` : modelID;
  return (
    <>
      <Field required label={t("profileModelProvider")}>
        <Select
          value={providerID}
          required
          placeholder={busy ? t("profileLoadingModels") : t("profileProviderSelect")}
          selectedLabel={
            selectedProvider ? (
              <span className="flex w-full min-w-0 items-center justify-between gap-2">
                <span className="min-w-0 flex-1">
                  <ModelOptionLabel avatar={selectedProvider.avatar} model={selectedProvider.displayName} />
                </span>
                <ModelProviderBalanceBadge balance={selectedProvider.balance} t={t} compact />
              </span>
            ) : undefined
          }
          triggerProps={{ "aria-label": t("profileModelProvider"), "aria-required": true }}
          onValueChange={(value) => {
            const provider = providerOptions.find((option) => option.id === value);
            if (!provider) {
              onPatch({ model_id: "", model_provider_id: "", auto_profile: undefined });
              return;
            }
            if (provider.disabled || (provider.id === MODEL_PROVIDER_IDS.OpenCSG && !onRequireOpenCSGAuth())) return;
            onPatch({
              provider: providerNameForProviderID(provider.id),
              model_provider_id: provider.id,
              ...(provider.id !== providerID ? { auto_profile: undefined } : {}),
              model_id: deferModelSelection
                ? ""
                : defaultModelIDForProvider(provider.id, provider.models, provider.openCSGGateway),
            });
          }}
          options={providerOptions.map((option) => ({
            value: option.value,
            disabled: option.disabled,
            textValue: option.displayName,
            label: (
              <span className="flex w-full min-w-0 items-center justify-between gap-2">
                <span className="min-w-0 flex-1">
                  <ModelOptionLabel
                    avatar={option.avatar}
                    model={option.displayName}
                    provider={
                      option.models.length
                        ? t("modelProviderModelCount", { count: option.models.length })
                        : t("modelProviderNoModels")
                    }
                  />
                </span>
                <ModelProviderBalanceBadge balance={option.balance} t={t} compact />
              </span>
            ),
          }))}
        />
      </Field>
      <Field required label={t("profileModel")} hint={modelHint} error={modelSaveError}>
        <ConnectedModelPicker
          selectionLabel="model"
          placeholder={t(providerID ? "profileSelectModel" : "profileProviderSelectFirst")}
          providers={selectedProvider ? [{ ...selectedProvider, models: [...models] }] : []}
          providerID={providerID}
          modelID={pickerModelID}
          disabled={busy}
          onChoose={(id, model) => {
            if (id === MODEL_PROVIDER_IDS.OpenCSG && !onRequireOpenCSGAuth()) return;
            if (id === providerID && model === pickerModelID) return;
            onPatch({
              provider: providerNameForProviderID(id),
              model_provider_id: id,
              model_id: model,
              auto_profile: undefined,
            });
          }}
          t={t}
        />
      </Field>
    </>
  );
}
