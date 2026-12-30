import { useState } from "react";
import { ExternalLink } from "lucide-react";
import type { ModelProviderPayload } from "@/api/modelProviders";
import {
  Button,
  Select,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogCloseButton,
  DialogBody,
  DialogFooter,
  DialogTitle,
  DialogDescription,
  TextInput,
  TextArea,
  Field,
} from "@/components/ui";
import { useModelProviderPresets } from "@/hooks/useModelProviderPresets";
import {
  modelProviderProtocolOptions,
  modelProviderProtocolURL,
  usesModelProviderPresetURL,
} from "@/models/modelProviderPresets";
import {
  modelProviderDisplayNameExists,
  nextAvailableModelProviderDisplayName,
  parseModelProviderModelsText,
  type ModelProviderCatalog,
} from "@/models/modelProviders";
import type { LocaleCode, TranslateFn } from "@/models/conversations";
import { confirmWithFocusRecovery } from "@/shared/platform/confirm";
import styles from "./CreateModelProviderModal.module.css";

export type CreateModelProviderPayload = ModelProviderPayload;
export type CreateModelProviderModalProps = {
  busy: boolean;
  error?: string;
  locale?: LocaleCode;
  initialPreset?: string;
  focusFallback?: HTMLElement | null;
  modelProviders?: ModelProviderCatalog | null;
  onClearError?: () => void;
  onClose: () => void;
  onCreate: (payload: CreateModelProviderPayload) => Promise<void> | void;
  t: TranslateFn;
};

export function CreateModelProviderModal({
  busy,
  error = "",
  locale = "en",
  initialPreset = "",
  focusFallback,
  modelProviders = null,
  onClose,
  onClearError,
  onCreate,
  t,
}: CreateModelProviderModalProps) {
  const [opener] = useState(() => document.activeElement);
  const directory = useModelProviderPresets();
  const presets = directory.data?.presets ?? [];
  const [selected, setSelected] = useState(initialPreset);
  const [brand, setBrand] = useState("");
  const [regionID, setRegion] = useState("");
  const [query, setQuery] = useState("");
  const [apiKey, setKey] = useState("");
  const [visible, setVisible] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const [openSelect, setOpenSelect] = useState("");
  const [nameDraft, setName] = useState<string>();
  const [baseURL, setBaseURL] = useState<string>();
  const [protocol, setProtocol] = useState("");
  const [headers, setHeaders] = useState("");
  const [models, setModels] = useState("");
  const [imageEndpoints, setImageEndpoints] = useState("");
  const [localError, setLocalError] = useState("");
  const preset = presets.find((item) => item.id === selected);
  const isArkAPI = preset?.id === "volcengine";
  const defaultName = nextAvailableModelProviderDisplayName(modelProviders, preset?.name ?? "");
  const name = nameDraft ?? defaultName;
  const activeBrand = preset?.brand || brand;
  const region = preset?.regions.find((item) => item.id === regionID) ?? preset?.regions[0];
  const brandPresets = presets.filter((item) => item.brand === activeBrand);
  const brands = presets.filter((item, index) => presets.findIndex((other) => other.brand === item.brand) === index);
  const selectedProtocol = protocol || region?.default_protocol || preset?.api_protocol || "";
  const selectedURL = baseURL ?? modelProviderProtocolURL(region, selectedProtocol) ?? region?.base_url ?? "";
  const protocolOptions = modelProviderProtocolOptions(region, selectedURL);
  const protocolUnavailable = protocolOptions.some((option) => option.value === selectedProtocol && option.disabled);
  const duplicateName = Boolean(name.trim()) && modelProviderDisplayNameExists(modelProviders, name);
  const canConnect = Boolean(
    preset && name.trim() && apiKey.trim() && selectedURL.trim() && !duplicateName && !protocolUnavailable,
  );
  const cn = locale === "zh";
  const reset = () => {
    onClearError?.();
    setKey("");
    setVisible(false);
    setName(undefined);
    setBaseURL(undefined);
    setProtocol("");
    setHeaders("");
    setModels("");
    setImageEndpoints("");
    setLocalError("");
  };
  const selectService = (id: string) => {
    setSelected(id);
    setRegion("");
    reset();
  };
  const close = () => {
    if (busy) return;
    if (
      (apiKey || (nameDraft !== undefined && nameDraft !== defaultName) || headers || models || imageEndpoints) &&
      !confirmWithFocusRecovery(t("modelProviderDiscardConfirm"))
    )
      return;
    onClose();
  };
  function connect() {
    if (busy || !preset || !canConnect) return;
    setLocalError("");
    const imageModels = isArkAPI ? parseModelProviderModelsText(imageEndpoints) : [];
    if (imageModels.some((id) => !/^ep-\S+$/.test(id))) {
      setLocalError(t("modelConnectArkImageEndpointInvalid"));
      return;
    }
    let customHeaders: Record<string, string> | undefined;
    try {
      if (headers.trim()) {
        const parsed: unknown = JSON.parse(headers);
        if (
          !parsed ||
          typeof parsed !== "object" ||
          Array.isArray(parsed) ||
          Object.values(parsed).some((value) => typeof value !== "string")
        )
          throw new Error();
        customHeaders = parsed as Record<string, string>;
      }
    } catch {
      setLocalError(t("modelConnectHeadersInvalid"));
      return;
    }
    void onCreate({
      preset: preset.id,
      region: region?.id,
      api_protocol: selectedProtocol,
      api_key: apiKey.trim(),
      base_url: selectedURL.trim(),
      display_name: name.trim(),
      headers: customHeaders,
      models: parseModelProviderModelsText(models),
      ...(imageModels.length ? { image_models: imageModels } : {}),
      connect: true,
    });
  }
  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent
        overlayClassName={styles.backdrop}
        scrollBody
        className={styles.dialog}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          const target =
            opener instanceof HTMLElement && opener.isConnected && !opener.matches(":disabled")
              ? opener
              : focusFallback;
          if (target?.isConnected && !target.matches(":disabled")) target.focus();
        }}
        onEscapeKeyDown={(event) => {
          // Keep a fast Escape in a newly opened Select from dismissing its parent dialog.
          if (openSelect) {
            event.preventDefault();
            setOpenSelect("");
          }
        }}
      >
        <DialogHeader className={styles.header}>
          <div>
            <DialogTitle>
              {t(selected === "custom" ? "modelProviderCreateCustomTitle" : "modelProviderCreateTitle")}
            </DialogTitle>
            <DialogDescription>{t("modelConnectSubtitle")}</DialogDescription>
          </div>
          <DialogCloseButton className={styles.close} label={t("close")} disabled={busy} />
        </DialogHeader>
        <DialogBody className={styles.body}>
          {!preset ? (
            <>
              <TextInput
                type="search"
                autoFocus
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                aria-label={t("modelConnectBrandSearch")}
                placeholder={t("modelConnectBrandSearch")}
              />
              <div className={styles.brands}>
                {brands
                  .filter((item) =>
                    presets
                      .filter((p) => p.brand === item.brand)
                      .some((p) =>
                        `${p.brand_name} ${p.name} ${p.aliases.join(" ")}`.toLowerCase().includes(query.toLowerCase()),
                      ),
                  )
                  .map((item) => (
                    <button
                      type="button"
                      className={styles.brand}
                      key={item.brand}
                      onClick={() => {
                        setBrand(item.brand);
                        selectService(item.id);
                      }}
                    >
                      <img src={item.avatar} alt="" />
                      <span>
                        {cn
                          ? item.brand_name
                          : item.brand === "aliyun"
                            ? "Alibaba Cloud"
                            : item.brand === "volcengine"
                              ? "Volcengine Ark"
                              : item.brand === "zhipu"
                                ? "GLM / Z.ai"
                                : item.brand === "mimo"
                                  ? "Xiaomi MiMo"
                                  : item.brand === "custom"
                                    ? t("modelProviderPresetCustom")
                                    : item.brand_name}
                      </span>
                      <small>
                        {presets
                          .filter((p) => p.brand === item.brand)
                          .map((p) => p.name)
                          .join(" · ")}
                      </small>
                    </button>
                  ))}
              </div>
              {directory.isPending ? <p role="status">{t("loading")}</p> : null}
              {directory.isError ? (
                <div role="alert">
                  {t("modelConnectDirectoryError")}{" "}
                  <Button variant="secondaryGray" onClick={directory.refetch}>
                    {t("retry")}
                  </Button>
                </div>
              ) : null}
            </>
          ) : (
            <>
              <div className={styles.providerHeading}>
                <div className={styles.identity}>
                  <img src={preset.avatar} alt="" />
                  <div>
                    <strong>{preset.brand_name}</strong>
                    <p>{preset.name}</p>
                  </div>
                </div>
                <Button
                  variant="tertiaryGray"
                  className={styles.back}
                  size="sm"
                  disabled={busy}
                  onClick={() => {
                    setSelected("");
                    setBrand("");
                    reset();
                  }}
                >
                  {t("modelConnectChooseBrand")}
                </Button>
              </div>
              <div className={styles.basic}>
                {selected === "custom" ? (
                  <h3 className={styles.sectionTitle}>{t("modelProviderCreateIdentityTitle")}</h3>
                ) : null}
                <Field
                  className={styles.fullWidth}
                  label={t("modelProviderDisplayName")}
                  required
                  error={duplicateName ? t("modelProviderDuplicateDisplayName") : undefined}
                >
                  <TextInput
                    autoFocus
                    required
                    value={name}
                    disabled={busy}
                    onChange={(event) => {
                      setName(event.target.value);
                      onClearError?.();
                    }}
                  />
                </Field>
                {selected === "custom" ? (
                  <h3 className={styles.sectionTitle}>{t("modelProviderCreateConnectionTitle")}</h3>
                ) : null}
                <Field label={t("modelConnectService")} required>
                  <Select
                    open={openSelect === "service"}
                    onOpenChange={(open) => setOpenSelect(open ? "service" : "")}
                    value={preset.id}
                    disabled={busy}
                    onValueChange={selectService}
                    options={brandPresets.map((p) => ({ value: p.id, label: p.name }))}
                    triggerProps={{ "aria-label": t("modelConnectService") }}
                  />
                </Field>
                {preset.regions.length > 1 ? (
                  <Field label={t("modelConnectRegion")} required>
                    <Select
                      open={openSelect === "region"}
                      onOpenChange={(open) => setOpenSelect(open ? "region" : "")}
                      value={region?.id}
                      disabled={busy}
                      onValueChange={(id) => {
                        setRegion(id);
                        reset();
                      }}
                      options={preset.regions.map((r) => ({ value: r.id, label: r.name }))}
                      triggerProps={{ "aria-label": t("modelConnectRegion") }}
                    />
                  </Field>
                ) : null}
                <Field
                  className={preset.regions.length > 1 ? styles.fullWidth : undefined}
                  label={t("modelConnectProtocol")}
                  hint={protocolUnavailable ? t("modelConnectErrorProtocol") : undefined}
                  required
                >
                  <Select
                    open={openSelect === "protocol"}
                    onOpenChange={(open) => setOpenSelect(open ? "protocol" : "")}
                    value={selectedProtocol}
                    disabled={busy}
                    onValueChange={(value) => {
                      if (usesModelProviderPresetURL(region, selectedURL)) setBaseURL(undefined);
                      setProtocol(value);
                      onClearError?.();
                    }}
                    options={protocolOptions}
                    triggerProps={{ "aria-label": t("modelConnectProtocol") }}
                  />
                </Field>
                <Field className={styles.fullWidth} label={t("profileBaseURL")} required>
                  <TextInput
                    required
                    value={selectedURL}
                    disabled={busy}
                    onChange={(event) => setBaseURL(event.target.value)}
                  />
                </Field>
                <Field
                  className={`${styles.keyField} ${styles.fullWidth}`}
                  label={t("profileAPIKey")}
                  required
                  hint={t(
                    preset.id.includes("plan") || preset.id.includes("coding") || preset.id.includes("agent")
                      ? "modelConnectPlanHint"
                      : "modelProviderAPIKeyHint",
                  )}
                >
                  <div className={styles.keyLinks}>
                    {region?.key_url ? (
                      <a href={region.key_url} target="_blank" rel="noreferrer">
                        {t("modelConnectGetKey")}
                        <ExternalLink size={13} aria-hidden="true" />
                      </a>
                    ) : null}
                    {preset.docs_url ? (
                      <a href={preset.docs_url} target="_blank" rel="noreferrer">
                        {t("modelConnectDocs")}
                        <ExternalLink size={13} aria-hidden="true" />
                      </a>
                    ) : null}
                  </div>
                  <div className={styles.secret}>
                    <TextInput
                      required
                      type={visible ? "text" : "password"}
                      autoComplete="off"
                      value={apiKey}
                      disabled={busy}
                      onChange={(event) => {
                        setKey(event.target.value);
                        onClearError?.();
                      }}
                      aria-label={t("profileAPIKey")}
                      placeholder={t("profileAPIKeyNewPlaceholder")}
                    />
                    <Button
                      variant="tertiaryGray"
                      size="sm"
                      aria-pressed={visible}
                      aria-label={t(visible ? "modelProviderHideSecret" : "modelProviderShowSecret")}
                      onClick={() => setVisible(!visible)}
                    >
                      {t(visible ? "modelProviderHideSecret" : "modelProviderShowSecret")}
                    </Button>
                  </div>
                </Field>
              </div>
              <button
                type="button"
                className={styles.advancedToggle}
                aria-expanded={advanced}
                onClick={() => setAdvanced(!advanced)}
              >
                {advanced ? "▾" : "▸"} {t("modelConnectAdvanced")}
              </button>
              {advanced ? (
                <div className={styles.advanced}>
                  <Field label={t("profileHeaders")}>
                    <TextArea
                      value={headers}
                      disabled={busy}
                      onChange={(event) => setHeaders(event.target.value)}
                      placeholder={'{"X-Project": "project-id"}'}
                    />
                  </Field>
                  <Field
                    label={t(isArkAPI ? "modelConnectArkChatModels" : "modelProviderModels")}
                    hint={t(isArkAPI ? "modelConnectArkChatModelsHint" : "modelConnectManualModels")}
                  >
                    <TextArea
                      value={models}
                      disabled={busy}
                      onChange={(event) => setModels(event.target.value)}
                      placeholder="model-id"
                    />
                  </Field>
                  {isArkAPI ? (
                    <Field label={t("modelConnectArkImageEndpoints")} hint={t("modelConnectArkImageEndpointsHint")}>
                      <TextArea
                        value={imageEndpoints}
                        disabled={busy}
                        onChange={(event) => {
                          setImageEndpoints(event.target.value);
                          setLocalError("");
                          onClearError?.();
                        }}
                        placeholder="ep-..."
                      />
                    </Field>
                  ) : null}
                </div>
              ) : null}
              {selected === "custom" ? (
                <p className={styles.checkNote}>
                  <strong>{t("modelProviderCheck")}</strong>
                  <span>{t("modelProviderCreateCheckHint")}</span>
                </p>
              ) : null}
            </>
          )}
          {error || localError ? (
            <p className={styles.error} role="alert">
              {error || localError}
            </p>
          ) : null}
        </DialogBody>
        <DialogFooter className={styles.footer}>
          <Button variant="secondaryGray" disabled={busy} onClick={close}>
            {t("cancel")}
          </Button>
          <Button
            variant="primary"
            loading={busy}
            loadingLabel={t("modelConnectChecking")}
            disabled={!canConnect || busy}
            onClick={connect}
          >
            {t("modelConnectAction")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
