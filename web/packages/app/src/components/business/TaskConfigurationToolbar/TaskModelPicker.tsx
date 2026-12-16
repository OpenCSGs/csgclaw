import { useState } from "react";
import { Cpu, Settings2 } from "lucide-react";
import { Button, Combobox } from "@/components/ui";
import {
  ModelProviderBalanceBadge,
  modelProviderQuotaGroupDescription,
} from "@/components/business/ModelProviderBalanceBadge";
import { ModelOptionLabel } from "@/components/business/ProfileControls";
import { useOptionalWorkspaceControllerContext } from "@/hooks/workspace";
import {
  chatModelOption,
  modelIDsForPicker,
  modelContextHint,
  modelPickerLabel,
  modelPickerValue,
  type ModelProviderSelectOption,
} from "@/models/modelProviders";
import { modelQuotaRemainingLabel } from "@/models/modelProviderBalance";
import type { TranslateFn } from "@/models/conversations";
import styles from "./TaskConfigurationToolbar.module.css";

export function TaskModelPicker({
  providers,
  providerID,
  modelID,
  agentModelID,
  agentProviderID,
  followDefault,
  disabled,
  onChoose,
  onFollowDefault,
  t,
}: {
  providers: readonly ModelProviderSelectOption[];
  providerID: string;
  modelID: string;
  agentModelID: string;
  agentProviderID: string;
  followDefault: boolean;
  disabled: boolean;
  onChoose: (providerID: string, modelID: string) => Promise<void>;
  onFollowDefault: () => Promise<void>;
  t: TranslateFn;
}) {
  const controller = useOptionalWorkspaceControllerContext();
  const [open, setOpen] = useState(false);
  const [error, setError] = useState("");
  const current = providers.find((provider) => provider.id === providerID);
  const agentProvider = providers.find((provider) => provider.id === agentProviderID);
  const followHint = modelContextHint(t, agentProvider, agentModelID);
  const selectedModelLabel = modelPickerLabel(t, providerID, modelID, current?.openCSGGateway) || t("iaModelUnset");
  const encode = (id: string, model: string) => JSON.stringify([id, model]);
  const directories = providers
    .filter((provider) => !provider.disabled)
    .map((provider) => ({
      provider,
      groupDescription: modelProviderQuotaGroupDescription(provider.balance, t),
      models: modelIDsForPicker(
        provider,
        provider.models.filter(
          (model) => !provider.imageModels?.includes(model) && !provider.videoModels?.includes(model),
        ),
      ),
    }));
  return (
    <Combobox
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        setError("");
      }}
      value={followDefault ? "" : encode(providerID, modelPickerValue(current, modelID))}
      selectedLabel={
        <ModelOptionLabel
          avatar={current?.avatar}
          icon={current?.avatar ? undefined : <Cpu size={16} />}
          model={selectedModelLabel}
          title=""
        />
      }
      disabled={disabled}
      size="sm"
      triggerClassName={styles.modelTrigger}
      triggerProps={{ "aria-label": t("iaModelTitle"), "aria-description": selectedModelLabel }}
      triggerTooltip={selectedModelLabel}
      contentClassName={styles.modelMenu}
      contentProps={{ side: "top", align: "end" }}
      searchPlaceholder={t("iaModelSearch")}
      tabIntoFooter
      emptyLabel={t("iaModelEmpty")}
      options={[
        {
          value: "",
          alwaysVisible: true,
          disabled: Boolean(followHint),
          tooltip: followHint,
          textValue: t("iaModelFollowAgent"),
          label: (
            <ModelOptionLabel
              avatar={agentProvider?.avatar}
              title={followHint ? "" : undefined}
              model={t("iaModelFollowAgent")}
              provider={
                modelPickerLabel(t, agentProviderID, agentModelID, agentProvider?.openCSGGateway) ||
                t("iaModelFollowAgentHint")
              }
            />
          ),
        },
        ...directories.flatMap(({ provider, models, groupDescription }) =>
          models.map((model) => {
            const { disabled, tooltip, qualifier } = chatModelOption(t, provider, model);
            const label = modelPickerLabel(t, provider.id, model, provider.openCSGGateway);

            return {
              disabled,
              value: encode(provider.id, model),
              group: provider.displayName,
              groupKey: provider.id,
              groupMeta: <ModelProviderBalanceBadge balance={provider.balance} t={t} compact />,
              groupDescription,
              textValue: `${label} ${model} ${provider.displayName}`,
              tooltip,
              label: (
                <ModelOptionLabel
                  avatar={provider.avatar}
                  model={label}
                  title={tooltip ? "" : undefined}
                  badge={modelQuotaRemainingLabel(provider.modelQuotas?.get(model), t)}
                  qualifier={qualifier}
                />
              ),
            };
          }),
        ),
      ]}
      onValueChange={async (value) => {
        setError("");
        try {
          if (!value) await onFollowDefault();
          else {
            const [id, model] = JSON.parse(value) as [string, string];
            await onChoose(id, model);
          }
        } catch (cause) {
          setError(cause instanceof Error ? cause.message : t("sendFailed"));
          setOpen(true);
        }
      }}
      footer={
        <div className={styles.menuFooter}>
          {error ? (
            <p className={styles.error} role="alert">
              {error}
            </p>
          ) : null}
          {controller?.ready && controller.sidebarProps.onCreateModelProvider ? (
            <Button
              variant="tertiaryColor"
              size="sm"
              onClick={() => {
                setOpen(false);
                void controller.sidebarProps.onCreateModelProvider?.({
                  preset: "custom",
                  onConnected: () => setOpen(true),
                });
              }}
            >
              <Settings2 size={16} />
              {t("iaModelConfigure")}
            </Button>
          ) : null}
        </div>
      }
    />
  );
}
