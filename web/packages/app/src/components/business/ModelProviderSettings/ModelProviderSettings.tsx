import modelProviderSettingsStyles from "./ModelProviderSettings.module.css";
import { useModelProviderPresets } from "@/hooks/useModelProviderPresets";
import {
  modelProviderProtocolOptions,
  modelProviderProtocolURL,
  resolveModelProviderProtocol,
  usesModelProviderPresetURL,
  type ModelAPIProtocol,
} from "@/models/modelProviderPresets";
import { DefaultModelSettings } from "./DefaultModelSettings";
import directoryStyles from "./ProviderDirectory.module.css";
import { ModelMetadataFields } from "./ModelMetadataFields";
import { modelOverridesEqual, type ModelOverride } from "@/models/modelMetadata";
import { ModelProviderBalanceBadge } from "@/components/business/ModelProviderBalanceBadge";
import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertCircle,
  CheckCircle2,
  LogIn,
  RefreshCw,
  RotateCcw,
  Save,
  Trash2,
  Image as ImageIcon,
  Video,
} from "lucide-react";
import { errorMessage } from "@/api/client";
import { deleteModelProvider, updateModelProvider } from "@/api/modelProviders";
import { APIKeyField, ModelProviderModelList } from "@/components/business/ProfileControls";
import { StatusDot, InlineError, Field, TextInput, Select } from "@/components/ui";
import {
  Button,
  DismissibleAlert,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogRoot,
  DialogFooter,
  DialogTitle,
  Tooltip,
} from "@/components/ui";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { isAuthenticated } from "@/models/auth";
import {
  MODEL_PROVIDER_IDS,
  isRecommendedOpenCSGModel,
  mergeModelProviderModelIDs,
  modelIDsForPicker,
  modelPickerHint,
  modelPickerLabel,
  modelProviderMessageLabel,
  modelProviderStatusLabel,
  modelProviderAvatarPath,
  parseModelProviderModelsText,
  providerStatusTone,
  type ModelProvider,
} from "@/models/modelProviders";
import { WorkspacePaneTypes } from "@/models/routing";
import "./ModelProviderSettings.css";

type ProviderDraft = {
  apiProtocol: string;
  modelOverrides: Record<string, ModelOverride>;
  apiKey: string;
  baseURL: string;
  displayName: string;
  modelsText: string;
};

type ProviderCheckState = {
  lastCheckedAt?: string;
  message?: string;
  status: string;
};

function providerToDraft(provider: ModelProvider | null | undefined): ProviderDraft {
  return {
    apiProtocol: provider?.api_protocol || "",
    modelOverrides: provider?.model_overrides || {},
    apiKey: "",
    baseURL: provider?.base_url || "",
    displayName: provider?.display_name || provider?.id || "",
    modelsText: (provider?.models || []).join("\n"),
  };
}

function providerToCheckState(
  provider: Pick<ModelProvider, "last_checked_at" | "message" | "status"> | null | undefined,
): ProviderCheckState {
  return {
    lastCheckedAt: provider?.last_checked_at,
    message: provider?.message,
    status: provider?.status || "unknown",
  };
}

export function ModelProviderSettings({ embedded = false }: { embedded?: boolean }) {
  const controller = useWorkspaceControllerContext();
  const { activePane, modelProviders, refreshWorkspaceModelProviders, checkWorkspaceModelProvider, t } = controller;
  const [localProviderID, setLocalProviderID] = useState("");
  const providerID = embedded
    ? localProviderID || modelProviders?.providers[0]?.id || ""
    : activePane.type === WorkspacePaneTypes.modelProvider
      ? String(activePane.id || "")
      : "";
  const provider = useMemo(
    () => modelProviders?.providers.find((item) => item.id === providerID) ?? null,
    [modelProviders?.providers, providerID],
  );
  const draftSourceKey = provider ? `provider:${provider.id}` : `missing:${providerID}`;
  const draftSourceKeyRef = useRef(draftSourceKey);
  const providerBaseURL = provider?.base_url || "";
  const providerLastCheckedAt = provider?.last_checked_at;
  const providerMessage = provider?.message;
  const providerApiKeySet = Boolean(provider?.api_key_set);
  const providerModelCount = provider?.models.length ?? 0;
  const providerStatus = provider?.status || "unknown";
  const [draft, setDraft] = useState<ProviderDraft>(() => providerToDraft(provider));
  const [savedDraft, setSavedDraft] = useState<ProviderDraft>(() => providerToDraft(provider));
  const [checkState, setCheckState] = useState<ProviderCheckState>(() => providerToCheckState(provider));
  const [busy, setBusy] = useState("");
  const [saveStatus, setSaveStatus] = useState("");
  const [checkFeedback, setCheckFeedback] = useState("");
  const [error, setError] = useState("");
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false);
  const [deleteError, setDeleteError] = useState("");
  const [providerSearch, setProviderSearch] = useState("");
  const directory = useModelProviderPresets();
  const providerPreset = directory.data?.presets.find((preset) => preset.id === provider?.preset);
  const providerRegion =
    providerPreset?.regions.find((region) => region.id === provider?.region) ??
    providerPreset?.regions.find((region) => usesModelProviderPresetURL(region, providerBaseURL)) ??
    providerPreset?.regions[0];
  const protocolOptions = modelProviderProtocolOptions(providerRegion, draft.baseURL);
  const draftProtocol = resolveModelProviderProtocol(draft.apiProtocol, providerRegion, draft.baseURL);
  const persistedProtocol = resolveModelProviderProtocol(provider?.api_protocol, providerRegion, providerBaseURL);
  const [detailOpen, setDetailOpen] = useState(false);
  const isBuiltinCLI = provider?.id === "codex" || provider?.id === "claude_code";
  const isOpenCSG = provider?.id === MODEL_PROVIDER_IDS.OpenCSG;
  const canEditEndpoint = Boolean(provider && !isBuiltinCLI && !isOpenCSG);
  const canEditProtocol = canEditEndpoint && !provider?.builtin;
  const protocolIssue = !canEditProtocol
    ? undefined
    : !draftProtocol
      ? t("modelConnectProtocolRequired")
      : protocolOptions.some((option) => option.value === draftProtocol && option.disabled)
        ? t("modelConnectErrorProtocol")
        : undefined;
  const opencsgAuthenticatedForCheck = controller.ready && isAuthenticated(controller.sidebarProps?.authStatus);
  const opencsgModelsLoaded = isOpenCSG && providerStatus === "connected" && Boolean(provider?.models.length);

  const runCheckForDraft = useCallback(
    async (
      baseURL: string,
      apiKey: string,
      apiProtocol: ModelAPIProtocol | undefined,
      options: { showError?: boolean } = {},
    ) => {
      if (!providerID) {
        return;
      }
      if (options.showError) {
        setBusy("check");
        setError("");
        setSaveStatus("");
      }
      try {
        const previewConnection =
          baseURL.trim() !== providerBaseURL || Boolean(apiKey) || apiProtocol !== persistedProtocol;
        const { check, savedProvider } = await checkWorkspaceModelProvider(providerID, {
          connect: options.showError || undefined,
          api_protocol: apiProtocol,
          base_url: baseURL,
          api_key: apiKey,
        });
        if (!check.provider && !previewConnection) {
          await refreshWorkspaceModelProviders();
        }
        if (draftSourceKeyRef.current !== draftSourceKey || (check.provider && !savedProvider)) return;
        const checked = savedProvider ?? check;
        setCheckState(providerToCheckState(checked));
        if (checked.base_url || checked.status === "connected") {
          setDraft((current) => {
            if (
              current.baseURL.trim() !== baseURL.trim() ||
              current.apiKey.trim() !== apiKey.trim() ||
              resolveModelProviderProtocol(current.apiProtocol, providerRegion, current.baseURL) !== apiProtocol
            ) {
              return current;
            }
            return {
              ...current,
              baseURL: checked.base_url || current.baseURL,
              modelsText: checked.status === "connected" ? (checked.models ?? []).join("\n") : current.modelsText,
            };
          });
        }
        return checked;
      } catch (err) {
        if (options.showError) {
          setError(errorMessage(err, t("modelProviderCheckFailed")));
        }
      } finally {
        if (options.showError) {
          setBusy("");
        }
      }
    },
    [
      draftSourceKey,
      persistedProtocol,
      providerBaseURL,
      providerID,
      providerRegion,
      checkWorkspaceModelProvider,
      refreshWorkspaceModelProviders,
      t,
    ],
  );

  useEffect(() => {
    if (draftSourceKeyRef.current === draftSourceKey) {
      return;
    }
    draftSourceKeyRef.current = draftSourceKey;
    setDraft(providerToDraft(provider));
    setSavedDraft(providerToDraft(provider));
    setCheckFeedback("");
    setSaveStatus("");
    setError("");
  }, [draftSourceKey, provider]);

  useEffect(() => {
    if (!isOpenCSG && !isBuiltinCLI) {
      return;
    }
    setDraft((current) => ({
      ...current,
      baseURL: provider?.base_url || "",
      modelsText: (provider?.models || []).join("\n"),
    }));
  }, [isBuiltinCLI, isOpenCSG, provider]);

  useEffect(() => {
    setCheckState({
      lastCheckedAt: providerLastCheckedAt,
      message: providerMessage,
      status: providerStatus,
    });
  }, [providerLastCheckedAt, providerMessage, providerStatus]);

  const providerCheckActive = !embedded || detailOpen;
  useEffect(() => {
    if (!providerID || !providerCheckActive || (canEditProtocol && !persistedProtocol)) {
      return;
    }
    if (isOpenCSG && (!opencsgAuthenticatedForCheck || opencsgModelsLoaded)) {
      return;
    }
    // Leave empty providers unconfigured until the user supplies a connection or checks explicitly.
    if (!isOpenCSG && !isBuiltinCLI && !providerApiKeySet && providerModelCount === 0) {
      return;
    }
    void runCheckForDraft(providerBaseURL, "", persistedProtocol, { showError: true });
  }, [
    providerCheckActive,
    isOpenCSG,
    opencsgAuthenticatedForCheck,
    opencsgModelsLoaded,
    providerBaseURL,
    isBuiltinCLI,
    providerApiKeySet,
    providerModelCount,
    providerID,
    canEditProtocol,
    persistedProtocol,
    runCheckForDraft,
  ]);

  useEffect(() => {
    if (!providerID || !canEditEndpoint || protocolIssue) {
      return undefined;
    }
    const baseURL = draft.baseURL.trim();
    const apiKey = draft.apiKey.trim();
    if (!baseURL || (!apiKey && !provider?.api_key_set)) {
      return undefined;
    }
    if (baseURL === providerBaseURL && !apiKey && draftProtocol === persistedProtocol) {
      return undefined;
    }
    const timeout = window.setTimeout(() => {
      void runCheckForDraft(baseURL, apiKey, draftProtocol);
    }, 600);
    return () => window.clearTimeout(timeout);
  }, [
    canEditEndpoint,
    draft.apiKey,
    draft.baseURL,
    draftProtocol,
    persistedProtocol,
    protocolIssue,
    provider?.api_key_set,
    providerBaseURL,
    providerID,
    runCheckForDraft,
  ]);

  const providerCards = useMemo(() => modelProviders?.providers ?? [], [modelProviders?.providers]);
  const filteredProviderCards = useMemo(() => {
    const q = providerSearch.trim().toLowerCase();
    if (!q) return providerCards;
    return providerCards.filter(
      (item) =>
        (item.display_name || item.id).toLowerCase().includes(q) ||
        (item.kind || "").toLowerCase().includes(q) ||
        (item.base_url || "").toLowerCase().includes(q),
    );
  }, [providerCards, providerSearch]);

  if (!controller.ready) {
    return null;
  }

  if (!provider) {
    return (
      <section className={`${modelProviderSettingsStyles["model-provider-page"]} empty`}>
        <div className="empty-state">{t("profileSelectModel")}</div>
      </section>
    );
  }

  const authStatus = controller.sidebarProps?.authStatus ?? null;
  const authBusy = Boolean(controller.sidebarProps?.authBusy);
  const authPending = Boolean(controller.sidebarProps?.authPending);
  const opencsgSignedIn = isOpenCSG ? isAuthenticated(authStatus) : true;
  const effectiveStatus = checkState.status === "unknown" && !providerModelCount ? "unconfigured" : checkState.status;
  const effectiveTone = isOpenCSG && !opencsgSignedIn ? "warning" : providerStatusTone(effectiveStatus, provider);
  const providerSubtitle = isBuiltinCLI ? provider.kind : provider.base_url || draft.baseURL || provider.kind;
  const imageModels = new Set(provider.imageModels || []);
  const videoModels = new Set(provider.videoModels || []);
  const speechModels = new Set(provider.speechModels || []);
  const modelList = modelIDsForPicker(
    provider,
    mergeModelProviderModelIDs(
      isOpenCSG || isBuiltinCLI ? provider.models : parseModelProviderModelsText(draft.modelsText),
      provider.imageModels,
      provider.videoModels,
      provider.speechModels,
    ),
  );
  const dirty =
    draft.apiProtocol !== savedDraft.apiProtocol ||
    draft.apiKey !== savedDraft.apiKey ||
    draft.baseURL !== savedDraft.baseURL ||
    draft.displayName !== savedDraft.displayName ||
    !modelOverridesEqual(draft.modelOverrides, savedDraft.modelOverrides);

  const showOpenCSGSignIn = isOpenCSG && !opencsgSignedIn;
  const checkMessage =
    showOpenCSGSignIn || !checkState.status || effectiveStatus === "unconfigured"
      ? ""
      : modelProviderMessageLabel(checkState, t) ||
        (checkState.status === "connected" ? t("modelProviderConnected") : t("modelProviderCheck"));
  const statusLabel =
    isOpenCSG && !opencsgSignedIn
      ? t("csghubNotSignedIn")
      : checkState.status === "connected" || effectiveTone === "online"
        ? t("modelProviderConnected")
        : modelProviderStatusLabel(effectiveStatus, provider, t);

  async function runCheck() {
    if (protocolIssue) return;
    setCheckFeedback("");
    const result = await runCheckForDraft(draft.baseURL, draft.apiKey, draftProtocol, { showError: true });
    if (result?.status === "connected") setCheckFeedback(t("modelContextChecked"));
  }

  async function refreshModelMetadata() {
    if (protocolIssue) throw new Error(protocolIssue);
    const result = await runCheckForDraft(draft.baseURL, draft.apiKey, draftProtocol);
    if (result?.status !== "connected") {
      throw new Error(modelProviderMessageLabel(result, t) || t("modelContextCheckFailed"));
    }
  }

  async function saveProvider() {
    if (!provider || protocolIssue || (!provider.builtin && !draft.displayName.trim())) {
      return;
    }
    setBusy("save");
    setError("");
    setSaveStatus("");
    try {
      const submitted = { ...draft, apiProtocol: draftProtocol ?? "" };
      await updateModelProvider(
        provider.id,
        isOpenCSG
          ? { model_overrides: draft.modelOverrides }
          : {
              display_name: provider.builtin ? undefined : draft.displayName.trim(),
              api_protocol: draftProtocol,
              base_url: draft.baseURL,
              api_key: draft.apiKey,
              models: parseModelProviderModelsText(draft.modelsText),
              model_overrides: draft.modelOverrides,
            },
      );
      await refreshWorkspaceModelProviders();
      setSavedDraft({ ...submitted, apiKey: "" });
      setDraft((current) => ({
        ...current,
        apiProtocol: current.apiProtocol === draft.apiProtocol ? submitted.apiProtocol : current.apiProtocol,
        apiKey: current.apiKey === submitted.apiKey ? "" : current.apiKey,
      }));
      setSaveStatus(t("profileSavedToast"));
    } catch (err) {
      setError(errorMessage(err, t("modelContextSaveFailed")));
    } finally {
      setBusy("");
    }
  }

  async function removeProvider() {
    if (!provider || provider.builtin || busy) {
      return;
    }
    setBusy("delete");
    setDeleteError("");
    try {
      await deleteModelProvider(provider.id);
      setDeleteConfirmOpen(false);
      void refreshWorkspaceModelProviders();
      if (embedded) {
        setLocalProviderID("");
        setDetailOpen(false);
      } else controller.sidebarProps?.onSelectComputer?.();
    } catch (err) {
      setDeleteError(errorMessage(err, t("modelProviderDeleteFailed")));
    } finally {
      setBusy("");
    }
  }

  return (
    <Fragment>
      <section className={`${modelProviderSettingsStyles["model-provider-page"]}${embedded ? " embedded" : ""}`}>
        <header
          className={`${modelProviderSettingsStyles["model-provider-header"]} ${modelProviderSettingsStyles["model-provider-list-header"]}`}
        >
          <div className={modelProviderSettingsStyles["model-provider-header-main"]}>
            <div className={modelProviderSettingsStyles["model-provider-title-row"]}>
              <h1>{t("resourcesModelProvidersSection")}</h1>
              <span className={modelProviderSettingsStyles["model-provider-list-count-badge"]}>
                {filteredProviderCards.length}
              </span>
            </div>
            <p>{t("modelProviderCreateSubtitle")}</p>
          </div>
          <Button variant="primary" size="md" onClick={() => void controller.sidebarProps?.onCreateModelProvider?.()}>
            <span aria-hidden="true">+</span>
            {t("modelProviderAdd")}
          </Button>
        </header>

        <DefaultModelSettings catalog={modelProviders} t={t} />

        <label className={modelProviderSettingsStyles["model-provider-search"]}>
          <span className="sr-only">{t("modelProviderSearchPlaceholder")}</span>
          <TextInput
            className={modelProviderSettingsStyles["model-provider-search-input"]}
            type="search"
            value={providerSearch}
            placeholder={t("modelProviderSearchPlaceholder")}
            aria-label={t("modelProviderSearchPlaceholder")}
            onChange={(event) => setProviderSearch(event.currentTarget.value)}
          />
        </label>

        <section
          className={modelProviderSettingsStyles["model-provider-list-section"]}
          aria-label={t("resourcesModelProvidersSection")}
        >
          <div className={modelProviderSettingsStyles["model-provider-provider-grid"]}>
            {filteredProviderCards.map((item) => {
              const signedOut = item.id === MODEL_PROVIDER_IDS.OpenCSG && !isAuthenticated(authStatus);
              const itemStatus =
                signedOut || (item.status === "unknown" && !item.models.length) ? "unconfigured" : item.status;
              const itemTone = providerStatusTone(itemStatus, item);
              const itemStatusLabel = signedOut
                ? t("csghubNotSignedIn")
                : modelProviderStatusLabel(itemStatus, item, t);
              const active = (!embedded || detailOpen) && item.id === provider.id;
              const itemModelCount = mergeModelProviderModelIDs(
                item.models,
                item.imageModels,
                item.videoModels,
                item.speechModels,
              ).length;
              const itemMetaParts = [
                itemModelCount ? t("modelProviderModelCount", { count: itemModelCount }) : t("modelProviderNoModels"),
              ].filter(Boolean);
              return (
                <button
                  key={item.id}
                  type="button"
                  className={`${modelProviderSettingsStyles["model-provider-provider-card"]}${active ? " active" : ""}`}
                  onClick={() => {
                    if (embedded) {
                      if (
                        item.id === MODEL_PROVIDER_IDS.OpenCSG &&
                        !isAuthenticated(controller.sidebarProps?.authStatus)
                      ) {
                        controller.sidebarProps?.onRequireOpenCSGAuthentication?.();
                        return;
                      }
                      setLocalProviderID(item.id);
                      setDetailOpen(true);
                      return;
                    }
                    const selected = controller.sidebarProps?.onSelectModelProvider?.(item, {
                      requireAuthentication: true,
                    });
                    if (selected === false) {
                      return;
                    }
                    setDetailOpen(true);
                  }}
                >
                  <img
                    className={modelProviderSettingsStyles["model-provider-provider-icon"]}
                    src={modelProviderAvatarPath(item)}
                    alt=""
                    aria-hidden="true"
                  />
                  <span className={modelProviderSettingsStyles["model-provider-provider-copy"]}>
                    <span className={modelProviderSettingsStyles["model-provider-provider-title"]}>
                      <span className={modelProviderSettingsStyles["model-provider-provider-name"]}>
                        {item.display_name || item.id}
                      </span>
                      <ModelProviderBalanceBadge
                        balance={item.balance}
                        t={t}
                        compact
                        className={modelProviderSettingsStyles["model-provider-card-balance"]}
                      />
                    </span>
                    <span className={modelProviderSettingsStyles["model-provider-provider-description"]}>
                      {itemMetaParts.join(" · ") || item.kind || item.base_url || t("resourcesModelProvidersSection")}
                    </span>
                  </span>
                  <span className={`${modelProviderSettingsStyles["model-provider-card-status"]} ${itemTone}`}>
                    {itemStatusLabel}
                  </span>
                </button>
              );
            })}
          </div>
        </section>
        <section className={directoryStyles.directory} aria-label={t("modelConnectAvailable")}>
          <h2>{t("modelConnectAvailable")}</h2>
          <div className={directoryStyles.grid}>
            {(directory.data?.presets ?? [])
              .filter(
                (preset, index, all) =>
                  all.findIndex((p) => p.brand === preset.brand) === index &&
                  all.some(
                    (p) =>
                      p.brand === preset.brand &&
                      `${p.brand_name} ${p.name} ${p.aliases.join(" ")}`
                        .toLowerCase()
                        .includes(providerSearch.toLowerCase()),
                  ),
              )
              .map((preset) => (
                <button
                  type="button"
                  key={preset.brand}
                  className={directoryStyles.card}
                  onClick={() => void controller.sidebarProps?.onCreateModelProvider?.({ preset: preset.id })}
                >
                  <img src={preset.avatar} alt="" />
                  <span>
                    <strong>{preset.brand_name}</strong>
                    <small>
                      {(directory.data?.presets ?? [])
                        .filter((p) => p.brand === preset.brand)
                        .map((p) => p.name)
                        .join(" · ")}
                    </small>
                  </span>
                  <span aria-hidden="true">+</span>
                </button>
              ))}
          </div>
          {directory.isError ? (
            <Button variant="secondaryGray" onClick={directory.refetch}>
              {t("retry")}
            </Button>
          ) : null}
        </section>
      </section>

      <DialogRoot open={detailOpen} onOpenChange={setDetailOpen}>
        <DialogContent
          className={modelProviderSettingsStyles["model-provider-detail-dialog"]}
          overlayClassName={modelProviderSettingsStyles["model-provider-detail-backdrop"]}
        >
          <DialogHeader className={modelProviderSettingsStyles["model-provider-detail-header"]}>
            <img
              className={modelProviderSettingsStyles["model-provider-header-avatar"]}
              src={modelProviderAvatarPath(provider)}
              alt=""
              aria-hidden="true"
            />
            <div className={modelProviderSettingsStyles["model-provider-header-main"]}>
              <DialogTitle>{provider.display_name || provider.id}</DialogTitle>
              <p>{providerSubtitle}</p>
              {provider.model_source ? (
                <p>
                  {t("modelConnectModelSource")}:{" "}
                  {t(
                    provider.model_source === "preset"
                      ? "modelConnectSourcePreset"
                      : provider.model_source === "manual"
                        ? "modelConnectSourceManual"
                        : "modelConnectSourceUpstream",
                  )}
                </p>
              ) : null}
            </div>
            <div className={`${modelProviderSettingsStyles["model-provider-status-pill"]} ${effectiveTone}`}>
              <StatusDot className={effectiveTone} online={effectiveTone === "online"} />
              <span>{statusLabel}</span>
            </div>
            <DialogCloseButton label={t("close")} size="md" variant="tertiaryGray" />
          </DialogHeader>

          <DialogBody className={modelProviderSettingsStyles["model-provider-detail-body"]}>
            {error ? (
              <DismissibleAlert
                className={`${modelProviderSettingsStyles["model-provider-notice"]} warning`}
                messageKey={error}
                closeLabel={t("close")}
              >
                <AlertCircle size={16} aria-hidden="true" />
                <span>{error}</span>
              </DismissibleAlert>
            ) : null}

            {showOpenCSGSignIn ? (
              <DismissibleAlert
                className={`${modelProviderSettingsStyles["model-provider-notice"]} warning opencsg-signin-warning`}
                messageKey={t("modelProviderOpenCSGSignInRequired")}
                closeLabel={t("close")}
              >
                <AlertCircle size={16} aria-hidden="true" />
                <span>{t("modelProviderOpenCSGSignInRequired")}</span>
              </DismissibleAlert>
            ) : null}
            {checkMessage ? (
              <DismissibleAlert
                className={`${modelProviderSettingsStyles["model-provider-notice"]} ${effectiveTone === "warning" ? "warning" : "success"}`}
                messageKey={checkMessage}
                closeLabel={t("close")}
              >
                {effectiveTone === "warning" ? (
                  <AlertCircle size={16} aria-hidden="true" />
                ) : (
                  <CheckCircle2 size={16} aria-hidden="true" />
                )}
                <span>{checkMessage}</span>
              </DismissibleAlert>
            ) : null}

            <div className={modelProviderSettingsStyles["model-provider-grid"]}>
              <section className={modelProviderSettingsStyles["model-provider-card"]}>
                <div className={modelProviderSettingsStyles["model-provider-card-heading"]}>
                  <h2>{t("modelProviderConfiguration")}</h2>
                  <p>
                    {isOpenCSG
                      ? t("modelProviderOpenCSGSettings")
                      : provider.builtin
                        ? t("modelProviderBuiltinSettings")
                        : t("modelProviderCustomSettings")}
                  </p>
                </div>
                {isOpenCSG ? (
                  <div className="opencsg-gateway-panel">
                    <div className="opencsg-gateway-address">
                      <span>{t("modelProviderAIGatewayAddress")}</span>
                      <code>{provider.base_url || draft.baseURL}</code>
                    </div>
                  </div>
                ) : (
                  <div className={modelProviderSettingsStyles["model-provider-form-grid"]}>
                    {!provider.builtin ? (
                      <Field
                        className={modelProviderSettingsStyles["model-provider-name-field"]}
                        label={t("modelProviderDisplayName")}
                        required
                      >
                        <TextInput
                          required
                          value={draft.displayName}
                          onInput={(event) => {
                            const value = event.currentTarget.value;
                            setDraft((current) => ({ ...current, displayName: value }));
                          }}
                        />
                      </Field>
                    ) : null}
                    {canEditEndpoint ? (
                      <>
                        <Field label={t("profileBaseURL")}>
                          <TextInput
                            value={draft.baseURL}
                            onInput={(event) => {
                              const value = event.currentTarget.value;
                              setDraft((current) => ({ ...current, baseURL: value }));
                            }}
                            placeholder="https://api.openai.com/v1"
                          />
                        </Field>
                        {canEditProtocol ? (
                          <Field label={t("modelConnectProtocol")} hint={protocolIssue} required>
                            <Select
                              value={draftProtocol ?? ""}
                              onValueChange={(apiProtocol) =>
                                setDraft((current) => ({
                                  ...current,
                                  apiProtocol,
                                  baseURL: usesModelProviderPresetURL(providerRegion, current.baseURL)
                                    ? (modelProviderProtocolURL(providerRegion, apiProtocol) ?? current.baseURL)
                                    : current.baseURL,
                                }))
                              }
                              options={protocolOptions}
                              placeholder={t("modelConnectSelectProtocol")}
                              triggerProps={{ "aria-label": t("modelConnectProtocol") }}
                            />
                          </Field>
                        ) : null}
                        <APIKeyField
                          t={t}
                          value={draft.apiKey}
                          profile={provider}
                          unchangedHint={t("modelProviderStoredAPIKeyHint")}
                          onInput={(event) => {
                            const value = event.currentTarget.value;
                            setDraft((current) => ({ ...current, apiKey: value }));
                          }}
                        />
                      </>
                    ) : null}
                  </div>
                )}
              </section>

              <section
                className={`${modelProviderSettingsStyles["model-provider-card"]} ${modelProviderSettingsStyles["model-provider-models-card"]}`}
              >
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className={modelProviderSettingsStyles["model-provider-card-heading"]}>
                    <h2>{t("profileModel")}</h2>
                    <p>
                      {modelList.length
                        ? t("modelProviderModelCount", { count: modelList.length })
                        : t("modelProviderNoModels")}
                    </p>
                  </div>
                  <Tooltip content={t("modelContextRestoreDefaultsHint")}>
                    <Button
                      size="sm"
                      disabled={
                        Boolean(busy) || !Object.values(draft.modelOverrides).some((value) => value.context_window)
                      }
                      onClick={() => {
                        setDraft((current) => ({ ...current, modelOverrides: {} }));
                        setError("");
                        setSaveStatus("");
                      }}
                    >
                      <RotateCcw size={14} aria-hidden="true" />
                      {t("modelContextRestoreDefaults")}
                    </Button>
                  </Tooltip>
                </div>
                <ModelProviderModelList
                  labelForModel={(model) => modelPickerLabel(t, provider.id, model, provider.openCSGGateway)}
                  hintForModel={(model) => modelPickerHint(t, provider.id, model, provider.openCSGGateway)}
                  qualifierForModel={(model) =>
                    isRecommendedOpenCSGModel(provider, model) ? t("modelRecommended") : undefined
                  }
                  renderDetails={(model) => {
                    const imageModel = imageModels.has(model);
                    const videoModel = videoModels.has(model);
                    const speechModel = speechModels.has(model);
                    if (imageModel || videoModel || speechModel) {
                      return (
                        <span className={modelProviderSettingsStyles["model-provider-model-kinds"]}>
                          {imageModel ? (
                            <Tooltip content={t("modelContextImageHint")}>
                              <span className="model-image-kind">
                                <ImageIcon size={14} aria-hidden="true" />
                                {t("modelContextImage")}
                              </span>
                            </Tooltip>
                          ) : null}
                          {videoModel ? (
                            <Tooltip content={t("modelContextVideoHint")}>
                              <span className="model-image-kind">
                                <Video size={14} aria-hidden="true" />
                                {t("modelContextVideo")}
                              </span>
                            </Tooltip>
                          ) : null}
                          {speechModel ? (
                            <span className="model-image-kind">{t("profileSpeechModelGroup")}</span>
                          ) : null}
                        </span>
                      );
                    }
                    return (
                      <ModelMetadataFields
                        model={model}
                        onRefresh={refreshModelMetadata}
                        metadata={provider.model_metadata?.[model]}
                        automatic={provider.model_defaults?.[model]}
                        changed={
                          (draft.modelOverrides[model]?.context_window || 0) !==
                          (savedDraft.modelOverrides[model]?.context_window || 0)
                        }
                        disabled={Boolean(busy)}
                        value={draft.modelOverrides[model]}
                        t={t}
                        onChange={(value) =>
                          setDraft((current) => {
                            const modelOverrides = { ...current.modelOverrides };
                            if (value) modelOverrides[model] = value;
                            else delete modelOverrides[model];
                            return { ...current, modelOverrides };
                          })
                        }
                      />
                    );
                  }}
                  emptyLabel={t("modelProviderNoModels")}
                  modelListLabel={t("modelProviderModels")}
                  models={modelList}
                  searchLabel={t("modelProviderModelSearch")}
                />
              </section>
            </div>
          </DialogBody>

          <DialogFooter>
            {!provider.builtin ? (
              <Tooltip content={t("agentDelete")}>
                <span>
                  <Button
                    variant="outlineDanger"
                    aria-label={t("agentDelete")}
                    onClick={() => {
                      setDeleteError("");
                      setDeleteConfirmOpen(true);
                    }}
                    disabled={Boolean(busy)}
                  >
                    <Trash2 size={16} aria-hidden="true" />
                  </Button>
                </span>
              </Tooltip>
            ) : null}
            <div
              className={`${modelProviderSettingsStyles["model-provider-footer-feedback"]}${error ? " has-error" : dirty ? " is-pending" : ""}`}
              role="status"
              aria-live="polite"
            >
              {busy === "save" ? (
                t("modelContextSaving")
              ) : busy === "check" ? (
                t("profileLoadingModels")
              ) : error ? (
                <span title={error}>{error}</span>
              ) : dirty ? (
                t("modelContextUnsaved")
              ) : saveStatus ? (
                <>
                  <CheckCircle2 size={15} aria-hidden="true" />
                  {saveStatus}
                </>
              ) : (
                checkFeedback
              )}
            </div>
            <Button
              variant="secondaryGray"
              onClick={runCheck}
              disabled={Boolean(busy) || Boolean(protocolIssue)}
              loading={busy === "check"}
              loadingLabel={t("profileLoadingModels")}
            >
              <RefreshCw size={16} aria-hidden="true" />
              {busy === "check" ? t("profileLoadingModels") : t("modelProviderCheck")}
            </Button>
            <Button
              variant="primary"
              onClick={saveProvider}
              disabled={
                Boolean(busy) ||
                Boolean(protocolIssue) ||
                showOpenCSGSignIn ||
                (!provider.builtin && !draft.displayName.trim())
              }
              loading={busy === "save"}
              loadingLabel={t("modelContextSaving")}
            >
              {saveStatus && !dirty ? (
                <CheckCircle2 size={16} aria-hidden="true" />
              ) : (
                <Save size={16} aria-hidden="true" />
              )}
              {busy === "save"
                ? t("modelContextSaving")
                : saveStatus && !dirty
                  ? t("profileSavedToast")
                  : t("agentUpdateSave")}
            </Button>
            {showOpenCSGSignIn ? (
              <Button variant="primary" onClick={() => void controller.sidebarProps?.onLogin?.()} disabled={authBusy}>
                <LogIn size={16} aria-hidden="true" />
                {authPending ? t("csghubReauthorize") : t("csghubSignIn")}
              </Button>
            ) : null}
          </DialogFooter>
        </DialogContent>
      </DialogRoot>

      <DialogRoot
        open={deleteConfirmOpen}
        onOpenChange={(open) => {
          if (busy !== "delete") setDeleteConfirmOpen(open);
        }}
      >
        <DialogContent className={modelProviderSettingsStyles["model-provider-delete-dialog"]}>
          <DialogHeader>
            <div>
              <DialogTitle>{t("modelProviderDeleteTitle")}</DialogTitle>
              <DialogDescription>
                {t("modelProviderDeleteConfirm", { name: provider.display_name || provider.id })}
              </DialogDescription>
            </div>
            <DialogCloseButton label={t("close")} size="sm" variant="tertiaryGray" disabled={busy === "delete"} />
          </DialogHeader>
          {deleteError ? (
            <DialogBody>
              <InlineError as="p" role="alert">
                {deleteError}
              </InlineError>
            </DialogBody>
          ) : null}
          <DialogFooter>
            <Button variant="secondaryGray" onClick={() => setDeleteConfirmOpen(false)} disabled={busy === "delete"}>
              {t("cancel")}
            </Button>
            <Button variant="danger" onClick={() => void removeProvider()} loading={busy === "delete"}>
              {t("agentDelete")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </Fragment>
  );
}
