import profileFormLayoutStyles from "@/components/business/ProfileControls/ProfileFormLayout.module.css";
import { AgentModelConfiguration } from "@/components/business/AgentModelConfiguration";
import { BOT_TYPE_NORMAL } from "@/shared/constants/agents";
import { useEffect, useRef, useState, type SetStateAction } from "react";
import {
  AgentCreateProgress,
  type AgentCreateProgressProps,
  EnvKeyValueEditor,
  isBlank,
  MCPServersPanel,
  NotifierControls,
  RuntimeOptionsFields,
  AgentSaveError,
} from "@/components/business/ProfileControls";
import {
  Field,
  TextInput,
  TextArea,
  Button,
  Select,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogBody,
  DialogFooter,
  DialogTitle,
  DialogDescription,
  DialogCloseButton,
} from "@/components/ui";
import { AgentAvatarContent, AgentAvatarPicker } from "@/components/business/AgentAvatar";
import { RuntimeInstallProgress } from "@/components/business/RuntimeInstallProgress";
import type { AgentRuntimeInstallation } from "@/api/agentRuntimes";
import {
  agentRuntimeKind,
  agentDraftMissingRequiredEnv,
  agentTemplateDisplayName,
  composeLegacyRuntimeKind,
  draftRuntimeOptionsForSave,
  formatRuntimeKindLabel,
  isNotificationBotDraftContext,
  normalizeRuntimeName,
  notifierFormIsComplete,
  runtimeOptionSchemasForAgent,
  supportsMCPServers,
} from "@/models/agents";
import type { AgentDraft, AgentLike, RuntimeBootstrapConfig } from "@/models/agents";
import {
  modelIDsForProviderSelection,
  providerNameForProviderID,
  modelProviderAvatarPath,
  modelProviderSelectOptionsFromCatalog,
  selectorForProviderModel,
  type ModelProviderCatalog,
  type ModelProviderOption,
} from "@/models/modelProviders";
import type { TranslateFn } from "@/models/conversations";
import type { LocaleCode } from "@/models/conversations";
import type { HubTemplate } from "@/models/hubWorkspace";
import type { AgentCreationResources } from "@/models/agentCreation";
import { AgentCreateWizard } from "./AgentCreateWizard";
import { CreationExitDialog } from "./CreationExitDialog";
import { useCreationExit } from "./useCreationExit";
import styles from "./AgentProfileModal.module.css";

type AgentModalMode = "create" | "edit";
type AgentCreateMode = "template" | "custom";
type AgentDraftUpdate = SetStateAction<AgentDraft | null>;
type VoidOrPromise = void | Promise<void>;

export type AgentProfileModalProps = {
  agentBusy?: boolean;
  agentInitializing?: boolean;
  agentCreateBotKind: string;
  agentCreateMode?: AgentCreateMode;
  creationWizard?: boolean;
  openCSGAuthenticated?: boolean;
  agentDraft: AgentDraft;
  agentError?: string;
  agentBillingURL?: string;
  agentModelBusy?: boolean;
  agentModalMode: AgentModalMode;
  agentModelOptions?: ModelProviderOption[];
  modelProviders?: ModelProviderCatalog | null;
  agentModels?: string[];
  agentProgress?: AgentCreateProgressProps["progress"];
  runtimeInstallBusy?: boolean;
  runtimeInstallError?: string;
  runtimeInstallation?: AgentRuntimeInstallation | null;
  authBusyProvider?: string;
  authStatuses?: unknown;
  bootstrapConfig?: RuntimeBootstrapConfig | null;
  editingAgent?: AgentLike | null;
  hubTemplates?: HubTemplate[];
  managerAgent?: AgentLike | null;
  notifierWebhookPublicOrigin?: string;
  onAgentCreateBotKindChange: (kind: string) => void;
  onBrowseTemplates?: () => void;
  onAgentDraftChange: (update: AgentDraftUpdate) => void;
  onAgentModelsReset: () => void;
  onClose: () => void;
  onProviderLogin?: (provider: string) => VoidOrPromise;
  onRequireOpenCSGAuth?: () => boolean;
  onInstallRuntime?: (name: string) => VoidOrPromise;
  onSave: (resources?: AgentCreationResources) => VoidOrPromise;
  locale: LocaleCode;
  t: TranslateFn;
};

export function AgentProfileModal({
  t,
  agentModalMode,
  agentCreateBotKind,
  agentCreateMode = "custom",
  creationWizard = false,
  openCSGAuthenticated = false,
  editingAgent,
  agentDraft,
  onBrowseTemplates,
  onAgentDraftChange: applyAgentDraftChange,
  hubTemplates = [],
  bootstrapConfig = null,
  agentModelOptions = [],
  modelProviders = null,
  agentModels = [],
  agentModelBusy = false,
  notifierWebhookPublicOrigin = "",
  agentError = "",
  agentBillingURL = "",
  agentProgress = null,
  agentBusy = false,
  agentInitializing = false,
  runtimeInstallBusy = false,
  runtimeInstallError = "",
  runtimeInstallation = null,
  locale,
  onClose,
  onRequireOpenCSGAuth = () => true,
  onInstallRuntime = () => {},
  onSave,
}: AgentProfileModalProps) {
  const [mcpServersInvalid, setMCPServersInvalid] = useState(false);
  const [originalFields, setOriginalFields] = useState(() => new Map<keyof AgentDraft, AgentDraft[keyof AgentDraft]>());
  const [resourcesDirty, setResourcesDirty] = useState(false);

  function onAgentDraftChange(next: AgentDraft) {
    if (agentModalMode === "create") {
      // Capture only user-edited fields so hydrated defaults do not mark the form dirty.
      setOriginalFields((current) => {
        const original = new Map(current);
        for (const key of Object.keys(next) as (keyof AgentDraft)[]) {
          if (original.has(key)) continue;
          const originalValue = creationDraftFieldValue(agentDraft, key);
          if (!sameDraftField(key, originalValue, creationDraftFieldValue(next, key))) {
            original.set(key, originalValue);
          }
        }
        return original;
      });
    }
    applyAgentDraftChange(next);
  }

  const dirty =
    agentModalMode === "create" &&
    (mcpServersInvalid ||
      resourcesDirty ||
      Array.from(originalFields).some(
        ([key, value]) => !sameDraftField(key, value, creationDraftFieldValue(agentDraft, key)),
      ));
  const creationExit = useCreationExit(dirty, agentBusy);
  const close = () => creationExit.requestExit(onClose);
  const browseTemplates = onBrowseTemplates ? () => creationExit.requestExit(onBrowseTemplates) : undefined;
  const contentRef = useRef<HTMLDivElement>(null);
  const nameRef = useRef<HTMLInputElement>(null);
  const createBotKind = agentModalMode === "create" ? agentCreateBotKind : undefined;
  const isNotificationContext = isNotificationBotDraftContext(agentDraft, editingAgent, createBotKind);
  const isWorkerCreate = agentModalMode === "create" && !isNotificationContext;
  const isTemplateCreate = isWorkerCreate && agentCreateMode === "template";
  const missingRequiredEnv = isTemplateCreate && agentDraftMissingRequiredEnv(agentDraft);
  const isCustomCreate = isWorkerCreate && agentCreateMode === "custom";
  const useWizard = creationWizard && isCustomCreate;
  const showMCPServers = !useWizard && !isNotificationContext && supportsMCPServers(agentDraft.runtime_kind);
  const runtimeOptionSchemas = isNotificationContext
    ? []
    : runtimeOptionSchemasForAgent(
        agentDraft.runtime_kind,
        agentModalMode === "edit" ? editingAgent : null,
        bootstrapConfig,
      );
  const fallbackProviderID = String(agentDraft.model_provider_id || "").trim();
  const fallbackModelOptions =
    agentModelOptions.length > 0
      ? agentModelOptions
      : fallbackProviderID
        ? agentModels.map((model) => ({
            value: selectorForProviderModel(fallbackProviderID, model),
            label: `${fallbackProviderID} / ${model}`,
            providerID: fallbackProviderID,
            providerDisplayName: fallbackProviderID,
            providerAvatar: modelProviderAvatarPath(fallbackProviderID),
            modelID: model,
          }))
        : [];
  const providerOptions = modelProviderSelectOptionsFromCatalog(modelProviders, fallbackModelOptions);
  const selectedProviderID =
    agentDraft.model_provider_id ||
    providerOptions.find((option) => option.models.includes(agentDraft.model_id))?.id ||
    "";
  useEffect(() => {
    if (String(agentDraft.model_provider_id || "").trim() || !selectedProviderID) {
      return;
    }
    applyAgentDraftChange({
      ...agentDraft,
      provider: providerNameForProviderID(selectedProviderID),
      model_provider_id: selectedProviderID,
    });
  }, [agentDraft, applyAgentDraftChange, selectedProviderID]);
  const selectedProvider = providerOptions.find((option) => option.id === selectedProviderID) ?? null;
  const selectedProviderModels = modelIDsForProviderSelection(selectedProviderID, selectedProvider?.models ?? []);
  const selectedModelValue = agentDraft.model_id || "";
  const selectedWorkerTemplate = hubTemplates.find((item) => item.id === agentDraft.from_template) ?? null;
  const selectedTemplateName =
    agentTemplateDisplayName(selectedWorkerTemplate) || agentDraft.template_name || agentDraft.from_template;
  const sandboxEnabled = false;
  const runtimeChoices = Array.isArray(bootstrapConfig?.worker_runtime_choices)
    ? bootstrapConfig.worker_runtime_choices
    : [];
  const codexChoice = runtimeChoices.find(
    (item) => !item?.sandbox_enabled && normalizeRuntimeName(item?.name) === "codex",
  );
  const hostRuntimeChoices = runtimeChoices.filter((item) => !item?.sandbox_enabled);
  const requestedRuntimeName = normalizeRuntimeName(agentDraft.runtime_name || "codex");
  const selectedRuntimeName =
    !sandboxEnabled &&
    hostRuntimeChoices.length > 0 &&
    !hostRuntimeChoices.some((item) => normalizeRuntimeName(item?.name) === requestedRuntimeName)
      ? normalizeRuntimeName(codexChoice?.name || hostRuntimeChoices[0]?.name || "codex")
      : requestedRuntimeName;
  const selectedRuntimeChoice = runtimeChoices.find((item) => {
    const choiceSandboxEnabled = Boolean(item?.sandbox_enabled);
    const choiceRuntimeName = normalizeRuntimeName(item?.name);
    return choiceSandboxEnabled === sandboxEnabled && choiceRuntimeName === selectedRuntimeName;
  });
  const selectedRuntimeMissing = isWorkerCreate && selectedRuntimeChoice?.installed === false;
  const selectedRuntimeUnavailable = selectedRuntimeMissing;
  const selectedRuntimeInstallable = selectedRuntimeMissing && selectedRuntimeChoice?.installable === true;
  const runtimeMessageKey = String(selectedRuntimeChoice?.message_code || "").trim();
  const localizedRuntimeMessage = runtimeMessageKey ? t(`errors.${runtimeMessageKey}`) : "";
  const resolvedRuntimeMessage =
    (runtimeMessageKey && localizedRuntimeMessage !== `errors.${runtimeMessageKey}` ? localizedRuntimeMessage : "") ||
    selectedRuntimeChoice?.message ||
    t("runtimeSandboxUnavailableReason");
  const selectedRuntimeUnavailableMessage =
    selectedRuntimeMissing && !selectedRuntimeInstallable
      ? sandboxEnabled
        ? t("runtimeSandboxUnavailable", {
            reason: resolvedRuntimeMessage,
          })
        : resolvedRuntimeMessage || t("runtimeCodexNotInstalled")
      : "";
  const runtimeAvailabilityNotice = selectedRuntimeInstallable ? (
    <div className="agent-runtime-install-notice" role="status" aria-live="polite">
      <div className="agent-runtime-install-copy">
        <strong>{t("runtimeInstallRequiredTitle")}</strong>
        <span>{t("runtimeInstallRequiredDescription")}</span>
        {runtimeInstallError ? <small className="field-warning">{runtimeInstallError}</small> : null}
      </div>
      <Button
        variant="primary"
        size="sm"
        loading={runtimeInstallBusy}
        loadingLabel={t("computerRuntimeInstalling")}
        onClick={() => void onInstallRuntime(selectedRuntimeName)}
      >
        {t("computerRuntimeInstall")}
      </Button>
      {runtimeInstallBusy ? (
        <div className="agent-runtime-install-progress">
          <RuntimeInstallProgress installation={runtimeInstallation} t={t} />
        </div>
      ) : null}
    </div>
  ) : selectedRuntimeUnavailableMessage ? (
    <div className="agent-runtime-install-notice is-error" role="alert">
      <small className="field-warning">{selectedRuntimeUnavailableMessage}</small>
    </div>
  ) : null;

  useEffect(() => {
    if (!showMCPServers) {
      setMCPServersInvalid(false);
    }
  }, [showMCPServers]);

  const saveDisabled =
    agentBusy ||
    agentInitializing ||
    mcpServersInvalid ||
    isBlank(agentDraft.name) ||
    (isNotificationContext
      ? !notifierFormIsComplete(agentDraft, editingAgent)
      : isTemplateCreate
        ? !agentDraft.from_template ||
          !agentDraft.model_provider_id ||
          !agentDraft.model_id ||
          missingRequiredEnv ||
          selectedRuntimeUnavailable
        : !agentDraft.model_provider_id || !agentDraft.model_id || selectedRuntimeUnavailable);

  const editor = (
    <div className={useWizard ? styles.wizardProfile : "profile-editor-shell"}>
      {agentInitializing ? <p role="status">{t("agentWizardLoadingConfiguration")}</p> : null}
      <section className={`profile-section ${profileFormLayoutStyles["profile-section"]} agent-identity-section`}>
        {!isNotificationContext ? (
          <div className="profile-section-heading">
            <div className={`profile-section-title ${profileFormLayoutStyles["profile-section-title"]}`}>
              {t("profileBasics")}
            </div>
            <p className="profile-section-description">{t("profileBasicsDescription")}</p>
          </div>
        ) : null}
        <div className="agent-section-form">
          <div className="agent-section-form-content agent-basics-form-content">
            <div className="agent-identity-layout">
              <div className={`agent-avatar-field ${styles.profileItem}`}>
                <span className={styles.profileItemLabel}>{t("agentAvatar")}</span>
                <AgentAvatarPicker
                  value={agentDraft.avatar}
                  t={t}
                  mode="edit"
                  onChange={(avatar) => onAgentDraftChange({ ...agentDraft, avatar })}
                />
              </div>
              <Field label={t("agentName")} required className="agent-name-field">
                <TextInput
                  ref={nameRef}
                  value={agentDraft.name}
                  required
                  aria-required="true"
                  onInput={(event) => onAgentDraftChange({ ...agentDraft, name: event.currentTarget.value })}
                  placeholder={t("agentNamePlaceholder")}
                />
              </Field>
              <Field label={t("agentDescription")} className="agent-description-field">
                <TextArea
                  className="compact-textarea"
                  value={agentDraft.description}
                  onInput={(event) => onAgentDraftChange({ ...agentDraft, description: event.currentTarget.value })}
                />
              </Field>
            </div>
            {isCustomCreate && browseTemplates ? (
              <div className={styles.browseTemplates}>
                <span>{t("iaCreateAgentBrowseTemplatesHint")}</span>
                <Button variant="secondaryGray" size="sm" onClick={browseTemplates} disabled={agentBusy}>
                  {t("iaCreateAgentBrowseTemplates")}
                </Button>
              </div>
            ) : null}
          </div>
        </div>
      </section>
      {isTemplateCreate ? (
        <section className={`profile-section ${profileFormLayoutStyles["profile-section"]}`}>
          <div className="profile-section-heading">
            <div className={`profile-section-title ${profileFormLayoutStyles["profile-section-title"]}`}>
              {t("createAgentTemplateSectionTitle")}
            </div>
            <p className="profile-section-description">{t("createAgentTemplateSectionDescription")}</p>
          </div>
          <div className="agent-section-form">
            <div
              className={`profile-grid ${profileFormLayoutStyles["profile-grid"]} profile-grid-compact ${profileFormLayoutStyles["profile-grid-compact"]} agent-basics-grid`}
            >
              <div className={`${styles.profileItem} span-2 ${profileFormLayoutStyles["span-2"]}`}>
                <span className={styles.profileItemLabel}>{t("templateLabel")}</span>
                <div className={styles.templateCard}>
                  <span className={styles.templateAvatar} aria-hidden="true">
                    <AgentAvatarContent
                      avatar={selectedWorkerTemplate?.avatar}
                      fallback={selectedTemplateName?.slice(0, 1)}
                    />
                  </span>
                  <span className={styles.templateCopy}>
                    <strong>{selectedTemplateName}</strong>
                    <small>{selectedWorkerTemplate?.description}</small>
                  </span>
                  {browseTemplates ? (
                    <Button variant="secondaryGray" size="sm" onClick={browseTemplates} disabled={agentBusy}>
                      {t("iaCreateAgentSwitchTemplate")}
                    </Button>
                  ) : null}
                </div>
                <small className={styles.templateHint}>{t("templateHelp")}</small>
              </div>
              {runtimeAvailabilityNotice}
              {selectedWorkerTemplate?.image_env?.length ? (
                <EnvKeyValueEditor
                  className={`span-2 ${profileFormLayoutStyles["span-2"]}`}
                  rows={agentDraft.envRows}
                  t={t}
                  onChange={(rows) => onAgentDraftChange({ ...agentDraft, envRows: rows })}
                />
              ) : null}
            </div>
          </div>
        </section>
      ) : null}
      {!isNotificationContext && !isTemplateCreate ? (
        <section className={`profile-section ${profileFormLayoutStyles["profile-section"]}`}>
          <div className="profile-section-heading">
            <div className={`profile-section-title ${profileFormLayoutStyles["profile-section-title"]}`}>
              {t("profileRuntimeSection")}
            </div>
            <p className="profile-section-description">{t("profileRuntimeSectionDescription")}</p>
          </div>
          <div className="agent-section-form">
            <div
              className={
                useWizard
                  ? styles.wizardRuntimeGrid
                  : `profile-grid ${profileFormLayoutStyles["profile-grid"]} profile-grid-compact ${profileFormLayoutStyles["profile-grid-compact"]} agent-basics-grid`
              }
            >
              {isWorkerCreate ? (
                <div className={useWizard ? styles.wizardRuntimeSelector : "agent-runtime-image-row"}>
                  <Field label={t("profileRuntimeKind")}>
                    <Select
                      value={selectedRuntimeName || "codex"}
                      onValueChange={(value) => {
                        onAgentDraftChange({
                          ...agentDraft,
                          bot_type: BOT_TYPE_NORMAL,
                          sandbox_enabled: false,
                          runtime_name: normalizeRuntimeName(value) || "codex",
                          runtime_kind: composeLegacyRuntimeKind(value, false) || "codex",
                          image: "",
                          from_template: "",
                          template_name: "",
                        });
                      }}
                      triggerProps={{ "aria-label": t("profileRuntimeKind") }}
                      options={hostRuntimeChoices.map((option) => ({
                        value: normalizeRuntimeName(option.name) || "",
                        label: option.label || normalizeRuntimeName(option.name) || "",
                        disabled: option.installed === false && option.installable !== true,
                      }))}
                    />
                  </Field>
                  {runtimeAvailabilityNotice}
                </div>
              ) : agentModalMode === "edit" ? (
                <Field label={t("profileRuntimeKind")} className={`span-2 ${profileFormLayoutStyles["span-2"]}`}>
                  <TextInput value={formatRuntimeKindLabel(agentRuntimeKind(editingAgent), t)} readOnly disabled />
                </Field>
              ) : null}
              {runtimeOptionSchemas.length > 0 ? (
                <RuntimeOptionsFields
                  draft={agentDraft}
                  locale={locale}
                  schemas={runtimeOptionSchemas}
                  onDraftChange={onAgentDraftChange}
                  directoryPickerAvailable={bootstrapConfig?.directory_picker_available !== false}
                  embedded
                />
              ) : null}
              {showMCPServers ? (
                <MCPServersPanel
                  draft={agentDraft}
                  t={t}
                  onDraftChange={onAgentDraftChange}
                  onInvalidChange={setMCPServersInvalid}
                />
              ) : null}
            </div>
          </div>
        </section>
      ) : null}
      {isNotificationContext ? (
        <NotifierControls
          agentID={agentModalMode === "edit" ? editingAgent?.id || "" : ""}
          draft={agentDraft}
          hideHeading
          t={t}
          webhookPublicOrigin={notifierWebhookPublicOrigin}
          onPatch={(patch) => onAgentDraftChange({ ...agentDraft, ...patch })}
        />
      ) : (
        <section className={`profile-section ${profileFormLayoutStyles["profile-section"]}`}>
          <div className="profile-section-heading">
            <div className={`profile-section-title ${profileFormLayoutStyles["profile-section-title"]}`}>
              {t("profileModelSection")}
            </div>
            <p className="profile-section-description">{t("profileModelSectionDescription")}</p>
          </div>
          <div className="agent-section-form">
            <div className="agent-section-form-content agent-model-form-content">
              <AgentModelConfiguration
                draft={agentDraft}
                providerOptions={providerOptions}
                providerID={selectedProviderID}
                modelID={selectedModelValue}
                models={selectedProviderModels}
                busy={agentModelBusy || agentBusy}
                onPatch={(patch) => onAgentDraftChange({ ...agentDraft, ...patch })}
                onRequireOpenCSGAuth={onRequireOpenCSGAuth}
                t={t}
              />
            </div>
          </div>
        </section>
      )}
      {!isNotificationContext && !isTemplateCreate ? (
        <>
          {!useWizard ? (
            <section
              className={`profile-section ${profileFormLayoutStyles["profile-section"]} agent-instructions-section`}
            >
              <div className={`profile-grid-compact ${profileFormLayoutStyles["profile-grid-compact"]}`}>
                <Field label={t("agentInstructions")} className={`span-2 ${profileFormLayoutStyles["span-2"]}`}>
                  <TextArea
                    className="compact-textarea"
                    value={agentDraft.instructions || ""}
                    placeholder={t("agentInstructionsPlaceholder")}
                    onInput={(event) => onAgentDraftChange({ ...agentDraft, instructions: event.currentTarget.value })}
                  />
                </Field>
              </div>
            </section>
          ) : null}
          <details className={`profile-section ${profileFormLayoutStyles["profile-section"]} agent-advanced-section`}>
            <summary
              className={`profile-section-title ${profileFormLayoutStyles["profile-section-title"]} agent-advanced-summary`}
            >
              {t("profileAdvanced")}
            </summary>
            <div className={`profile-advanced-grid ${profileFormLayoutStyles["profile-advanced-grid"]}`}>
              <EnvKeyValueEditor
                rows={agentDraft.envRows}
                t={t}
                onChange={(rows) => onAgentDraftChange({ ...agentDraft, envRows: rows })}
              />
            </div>
          </details>
        </>
      ) : null}
    </div>
  );
  const confirmation = <CreationExitDialog kind="agent" t={t} {...creationExit.confirmation} />;
  if (useWizard)
    return (
      <>
        <AgentCreateWizard
          profile={editor}
          instructions={agentDraft.instructions || ""}
          onInstructionsChange={(instructions) => onAgentDraftChange({ ...agentDraft, instructions })}
          valid={!saveDisabled}
          busy={agentBusy}
          error={agentError}
          billingURL={agentBillingURL}
          progress={agentProgress}
          authenticated={openCSGAuthenticated}
          onRequireAuth={onRequireOpenCSGAuth}
          onClose={close}
          onCloseAutoFocus={creationExit.restoreOpener}
          onFocusCapture={creationExit.rememberEditingFocus}
          onResourcesDirtyChange={setResourcesDirty}
          onSave={onSave}
          t={t}
        />
        {confirmation}
      </>
    );

  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent
        scrollBody
        className={`${styles.dialog} profile-modal agent-modal`}
        ref={contentRef}
        onOpenAutoFocus={(event) => {
          if (nameRef.current) {
            event.preventDefault();
            nameRef.current.focus();
          }
        }}
        onCloseAutoFocus={creationExit.restoreOpener}
        onFocusCapture={creationExit.rememberEditingFocus}
        onEscapeKeyDown={(event) => {
          if (agentBusy || contentRef.current?.querySelector('[role="dialog"][aria-modal="true"]'))
            event.preventDefault();
        }}
        onInteractOutside={(event) => {
          if (agentBusy) event.preventDefault();
        }}
      >
        <DialogHeader>
          <div>
            <DialogTitle>{agentModalMode === "create" ? t("createAgentTitle") : t("editAgentTitle")}</DialogTitle>
            <DialogDescription>
              {agentModalMode === "create"
                ? isNotificationContext
                  ? t("createAgentSubtitleNotifier")
                  : t("createAgentSubtitle")
                : t("editAgentSubtitle")}
            </DialogDescription>
          </div>
          <DialogCloseButton label={t("close")} disabled={agentBusy} />
        </DialogHeader>
        <DialogBody className={styles.body}>
          {editor}
          {agentError ? (
            <AgentSaveError billingURL={agentBillingURL} t={t}>
              {agentError}
            </AgentSaveError>
          ) : null}
          <AgentCreateProgress progress={agentProgress} t={t} />
        </DialogBody>
        <DialogFooter>
          <Button variant="secondaryGray" size="md" disabled={agentBusy} onClick={close}>
            {t("cancel")}
          </Button>
          <Button variant="primary" size="md" disabled={saveDisabled} loading={agentBusy} onClick={() => void onSave()}>
            {agentModalMode === "create" ? t("agentCreateSave") : t("agentUpdateSave")}
          </Button>
        </DialogFooter>
      </DialogContent>
      {confirmation}
    </DialogRoot>
  );
}

function creationDraftFieldValue(draft: AgentDraft, key: keyof AgentDraft) {
  return key === "runtime_options"
    ? draftRuntimeOptionsForSave({ runtime_options: draft.runtime_options })
    : draft[key];
}

function sameDraftField(
  key: keyof AgentDraft,
  original: AgentDraft[keyof AgentDraft],
  current: AgentDraft[keyof AgentDraft],
) {
  if (Object.is(original, current)) return true;
  if (key === "name" || key === "description" || key === "instructions") {
    return (original ?? "") === (current ?? "");
  }
  if (key === "envRows" && Array.isArray(original) && Array.isArray(current)) {
    const filledRows = (rows: AgentDraft["envRows"]) => rows.filter((row) => row.key.trim() || row.value);
    return JSON.stringify(filledRows(original)) === JSON.stringify(filledRows(current));
  }
  return JSON.stringify(original) === JSON.stringify(current);
}
