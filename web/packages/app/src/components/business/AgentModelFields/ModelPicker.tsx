import type { ReactNode } from "react";
import { Combobox } from "csgclaw-ui";
import { ModelOptionLabel } from "@/components/business/ProfileControls";
import type { TranslateFn } from "@/models/conversations";
import {
  isRecommendedOpenCSGModel,
  modelIDsForPicker,
  modelPickerHint,
  modelPickerLabel,
  modelPickerValue,
} from "@/models/modelProviders";

export type ModelPickerProps = {
  value: string;
  providerID?: string;
  models: readonly string[];
  renderOptionLabel?: (model: string) => ReactNode;
  disabled?: boolean;
  required?: boolean;
  placeholder: string;
  label?: string;
  unavailableLabel?: string;
  onChange: (value: string) => void;
  t: TranslateFn;
};

export function ModelPicker({
  value,
  providerID = "",
  models,
  renderOptionLabel,
  disabled,
  required,
  placeholder,
  label,
  onChange,
  t,
}: ModelPickerProps) {
  const uniqueModels = [...new Set(models)];
  const provider = { id: providerID };
  const modelLabel = (model: string, showBadge = true) => (
    <ModelOptionLabel
      model={modelPickerLabel(t, providerID, model)}
      title={modelPickerHint(t, providerID, model) ? "" : undefined}
      qualifier={showBadge && isRecommendedOpenCSGModel(provider, model) ? t("modelRecommended") : undefined}
      showAvatar={false}
    />
  );
  return (
    <Combobox
      value={modelPickerValue({ ...provider, models: uniqueModels }, value)}
      placeholder={placeholder}
      selectedLabel={value ? modelLabel(value, false) : undefined}
      disabled={disabled}
      required={required}
      onValueChange={onChange}
      triggerProps={{ "aria-label": label ?? t("profileModel"), "aria-required": required }}
      searchPlaceholder={t("modelProviderModelSearch")}
      emptyLabel={t("modelProviderNoModels")}
      options={modelIDsForPicker(provider, uniqueModels).map((model) => ({
        value: model,
        label: renderOptionLabel?.(model) ?? modelLabel(model),
        tooltip: modelPickerHint(t, providerID, model),
        textValue: `${model} ${modelPickerLabel(t, providerID, model)}`,
      }))}
    />
  );
}
