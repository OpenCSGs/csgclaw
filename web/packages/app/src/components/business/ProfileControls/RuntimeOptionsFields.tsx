import { useRef, useState } from "react";
import { ServerDirectoryPicker } from "@/components/business/ServerDirectoryPicker";
import { createTranslator, localizeAPIError } from "@/shared/i18n";
import profileFormLayoutStyles from "@/components/business/ProfileControls/ProfileFormLayout.module.css";
import profileControlsStyles from "./ProfileControls.module.css";
import {
  localizedRuntimeOptionChoiceDescription,
  localizedRuntimeOptionChoiceLabel,
  localizedRuntimeOptionDescription,
  localizedRuntimeOptionLabel,
  runtimeOptionValueForPath,
  setRuntimeOptionValue,
  type AgentDraft,
  type RuntimeOptionChoice,
  type RuntimeOptionSchema,
} from "@/models/agents";
import { Button } from "csgclaw-ui";
import { Field, TextInput, Select } from "@/components/ui";
import type { LocaleCode } from "@/models/conversations";
import { pickLocalDirectoryPath, nativeDirectoryPickerAvailable } from "./runtimeOptionDirectoryPicker";

export type RuntimeOptionsFieldsProps = {
  draft: AgentDraft;
  locale: LocaleCode;
  schemas?: RuntimeOptionSchema[] | null;
  onDraftChange: (draft: AgentDraft) => void;
  embedded?: boolean;
  directoryPickerAvailable?: boolean;
};

function directoryPickerLabel(locale: LocaleCode): string {
  return locale === "zh" ? "选择目录" : "Choose directory";
}

function clearFieldLabel(locale: LocaleCode): string {
  return locale === "zh" ? "清空" : "Clear";
}

function choiceForValue(choices: RuntimeOptionChoice[] | null | undefined, value: string) {
  return choices?.find((choice) => String(choice.value ?? "").trim() === value);
}

export function RuntimeOptionsFields({
  draft,
  locale,
  schemas = [],
  onDraftChange,
  embedded = false,
  directoryPickerAvailable = true,
}: RuntimeOptionsFieldsProps) {
  const [directory, setDirectory] = useState<{ key: string; initialPath: string }>();
  const [picking, setPicking] = useState(false);
  const [directoryError, setDirectoryError] = useState("");
  const pickerTrigger = useRef<HTMLButtonElement>(null);
  const t = createTranslator(locale);
  const useNativePicker = directoryPickerAvailable && nativeDirectoryPickerAvailable();
  function chooseDirectory(key: string, selected: string) {
    onDraftChange({
      ...draft,
      runtime_options: setRuntimeOptionValue(draft.runtime_options, key, selected),
    });
    return true;
  }
  if (!Array.isArray(schemas) || schemas.length === 0) {
    return null;
  }

  const fields = schemas.map((schema) => {
    const path = String(schema.path ?? "").trim();
    if (!path || path === "execution_mode") {
      return null;
    }
    const label = localizedRuntimeOptionLabel(schema, locale);
    const description = localizedRuntimeOptionDescription(schema, locale);
    const inputValue = runtimeOptionValueForPath(draft.runtime_options, path, String(schema.default_value ?? ""));
    const isDirectory = schema.type === "directory";
    const isSelect = schema.type === "select";
    const placeholder = isDirectory ? "/path/to/workspace" : "";
    if (isSelect) {
      const resolvedValue = inputValue || String(schema.default_value ?? schema.options?.[0] ?? "");
      return (
        <Field
          key={String(schema.key ?? path)}
          className={`span-2 ${profileFormLayoutStyles["span-2"]}`}
          label={label}
          hint={
            localizedRuntimeOptionChoiceDescription(choiceForValue(schema.choices, resolvedValue), locale) ||
            description
          }
        >
          <Select
            value={resolvedValue}
            onValueChange={(value) =>
              onDraftChange({
                ...draft,
                runtime_options: setRuntimeOptionValue(draft.runtime_options, path, value),
              })
            }
            options={(schema.options || []).map((value) => ({
              value,
              label: localizedRuntimeOptionChoiceLabel(choiceForValue(schema.choices, value), locale) || value,
            }))}
          />
        </Field>
      );
    }
    return (
      <Field
        as={isDirectory ? "div" : undefined}
        label={label}
        hint={description}
        required={Boolean(schema.required)}
        key={String(schema.key ?? path)}
        className={`span-2 ${profileFormLayoutStyles["span-2"]}`}
      >
        <div className={isDirectory ? profileControlsStyles["runtime-option-input-row"] : undefined}>
          <TextInput
            value={inputValue}
            required={Boolean(schema.required)}
            placeholder={placeholder}
            onInput={(event) =>
              onDraftChange({
                ...draft,
                runtime_options: setRuntimeOptionValue(draft.runtime_options, path, event.currentTarget.value),
              })
            }
          />
          {isDirectory ? (
            <>
              <Button
                variant="secondaryGray"
                size="md"
                className={profileControlsStyles["runtime-option-action"]}
                disabled={picking}
                onClick={async (event) => {
                  pickerTrigger.current = event.currentTarget;
                  setDirectoryError("");
                  if (!useNativePicker) {
                    setDirectory({ key: path, initialPath: inputValue });
                    return;
                  }
                  setPicking(true);
                  try {
                    const selected = await pickLocalDirectoryPath();
                    if (selected === undefined) setDirectory({ key: path, initialPath: inputValue });
                    else if (selected) chooseDirectory(path, selected);
                  } catch (error) {
                    setDirectoryError(localizeAPIError(error, t, t("errors.server_directory_unavailable")));
                  } finally {
                    setPicking(false);
                  }
                }}
              >
                {useNativePicker ? directoryPickerLabel(locale) : t("serverDirectoryChoose")}
              </Button>
              <Button
                variant="secondaryGray"
                size="md"
                className={profileControlsStyles["runtime-option-action"]}
                onClick={() =>
                  onDraftChange({
                    ...draft,
                    runtime_options: setRuntimeOptionValue(draft.runtime_options, path, ""),
                  })
                }
              >
                {clearFieldLabel(locale)}
              </Button>
            </>
          ) : null}
        </div>
      </Field>
    );
  });

  const contents = (
    <>
      {fields}
      {directoryError && <p role="alert">{directoryError}</p>}
      {directory && (
        <ServerDirectoryPicker
          initialPath={directory.initialPath}
          onChoose={(selected) => chooseDirectory(directory.key, selected)}
          onClose={() => setDirectory(undefined)}
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            pickerTrigger.current?.focus();
          }}
          t={t}
        />
      )}
    </>
  );

  if (embedded) return contents;
  return <div className={`profile-grid-compact ${profileFormLayoutStyles["profile-grid-compact"]}`}>{contents}</div>;
}
