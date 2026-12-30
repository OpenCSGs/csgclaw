import { useCallback, useEffect, useRef, useState } from "react";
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
  normalizeModelProviderID,
  type ModelProviderSelectOption,
} from "@/models/modelProviders";
import { modelQuotaRemainingLabel } from "@/models/modelProviderBalance";
import type { TranslateFn } from "@/models/conversations";
import styles from "./TaskConfigurationToolbar.module.css";

const GROUP_REFRESH_TIMEOUT_MS = 5_000;
const GROUP_ACTION_PREFIX = "__model_picker_group__:";
const EMPTY_GROUP_PREFIX = "__model_picker_empty__:";

type GroupRefreshState = { status: "loading" } | { status: "ready" } | { status: "error" };

const groupActionValue = (providerID: string) => `${GROUP_ACTION_PREFIX}${providerID}`;
const groupActionProviderID = (value: string) =>
  value.startsWith(GROUP_ACTION_PREFIX) ? value.slice(GROUP_ACTION_PREFIX.length) : "";

type PickerProvider = Pick<
  ModelProviderSelectOption,
  "id" | "lastCheckedAt" | "models" | "imageModels" | "videoModels" | "openCSGGateway"
>;

function pickerModels(provider: PickerProvider): string[] {
  return modelIDsForPicker(
    provider,
    provider.models.filter((model) => !provider.imageModels?.includes(model) && !provider.videoModels?.includes(model)),
  );
}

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
  const checkProvider = controller?.checkWorkspaceModelProvider;
  const canRefresh = typeof checkProvider === "function";
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [error, setError] = useState("");
  const [refreshStates, setRefreshStates] = useState<Record<string, GroupRefreshState>>({});
  const [unavailableSelection, setUnavailableSelection] = useState<{
    providerID: string;
    modelID: string;
    checkedAt?: string;
  } | null>(null);
  const openRef = useRef(false);
  const refreshSessionRef = useRef(0);
  const groupControllersRef = useRef(new Map<string, AbortController>());
  const requestedGroupsRef = useRef(new Set<string>());
  const normalizedProviderID = normalizeModelProviderID(providerID);
  const normalizedAgentProviderID = normalizeModelProviderID(agentProviderID);
  const selectionRef = useRef({ providerID: normalizedProviderID, modelID, followDefault });
  selectionRef.current = { providerID: normalizedProviderID, modelID, followDefault };
  const current = providers.find((provider) => normalizeModelProviderID(provider.id) === normalizedProviderID);
  const agentProvider = providers.find(
    (provider) => normalizeModelProviderID(provider.id) === normalizedAgentProviderID,
  );

  const cancelGroupRefreshes = useCallback(() => {
    refreshSessionRef.current += 1;
    const controllers = [...groupControllersRef.current.values()];
    groupControllersRef.current.clear();
    requestedGroupsRef.current.clear();
    for (const abort of controllers) abort.abort();
  }, []);

  useEffect(
    () => () => {
      openRef.current = false;
      cancelGroupRefreshes();
    },
    [cancelGroupRefreshes],
  );

  const requestGroupRefresh = useCallback(
    (rawProviderID: string, options?: { retry?: boolean }) => {
      if (!openRef.current || !canRefresh || !checkProvider) return;
      const id = normalizeModelProviderID(rawProviderID);
      if (!id || groupControllersRef.current.has(id)) return;
      if (!options?.retry && requestedGroupsRef.current.has(id)) return;
      requestedGroupsRef.current.add(id);
      const abort = new AbortController();
      groupControllersRef.current.set(id, abort);
      const session = refreshSessionRef.current;
      const finish = (status: "ready" | "error") => {
        if (session !== refreshSessionRef.current || groupControllersRef.current.get(id) !== abort) {
          return;
        }
        setRefreshStates((previous) => ({ ...previous, [id]: { status } }));
      };
      setRefreshStates((previous) => ({ ...previous, [id]: { status: "loading" } }));
      const timeoutID = window.setTimeout(() => {
        if (session !== refreshSessionRef.current || groupControllersRef.current.get(id) !== abort) {
          return;
        }
        finish("error");
        abort.abort();
        groupControllersRef.current.delete(id);
      }, GROUP_REFRESH_TIMEOUT_MS);
      void checkProvider(
        id,
        { connect: false, preserve_on_failure: true, discovery_only: true },
        { signal: abort.signal },
      )
        .then((result) => {
          if (abort.signal.aborted) return;
          const refreshedProvider = result.check?.provider ?? result.savedProvider;
          const connected = result.check?.status === "connected" && Boolean(refreshedProvider);
          finish(connected ? "ready" : "error");
          if (!connected || !refreshedProvider) return;
          const selection = selectionRef.current;
          if (
            normalizeModelProviderID(refreshedProvider.id) === id &&
            selection.providerID === id &&
            !selection.followDefault &&
            selection.modelID
          ) {
            const available = pickerModels(refreshedProvider).includes(
              modelPickerValue(refreshedProvider, selection.modelID),
            );
            setUnavailableSelection(
              available
                ? null
                : {
                    providerID: id,
                    modelID: selection.modelID,
                    checkedAt: result.check?.last_checked_at ?? refreshedProvider.last_checked_at,
                  },
            );
          }
        })
        .catch(() => {
          if (abort.signal.aborted) return;
          finish("error");
        })
        .finally(() => {
          window.clearTimeout(timeoutID);
          if (groupControllersRef.current.get(id) === abort) groupControllersRef.current.delete(id);
        });
    },
    [canRefresh, checkProvider],
  );

  const handleGroupVisible = useCallback(
    (groupKey: string) => {
      requestGroupRefresh(groupKey);
    },
    [requestGroupRefresh],
  );

  const handleSearchChange = useCallback(
    (query: string) => {
      setSearch(query.trim().toLocaleLowerCase());
      if (!query.trim()) return;
      for (const provider of providers) {
        if (!provider.disabled) requestGroupRefresh(provider.id);
      }
    },
    [providers, requestGroupRefresh],
  );

  const openPicker = () => {
    openRef.current = true;
    setSearch("");
    cancelGroupRefreshes();
    setRefreshStates({});
    setOpen(true);
    const target = !followDefault && current && !current.disabled ? current.id : "";
    if (target) requestGroupRefresh(target);
  };

  const closePicker = () => {
    openRef.current = false;
    cancelGroupRefreshes();
    setRefreshStates({});
    setOpen(false);
  };

  const handleOpenChange = (next: boolean) => {
    setError("");
    if (next) openPicker();
    else closePicker();
  };

  const followHint = modelContextHint(t, agentProvider, agentModelID);
  const selectedModelLabel = modelPickerLabel(t, providerID, modelID, current?.openCSGGateway) || t("iaModelUnset");
  const currentModels = current ? pickerModels(current) : [];
  const providerMissingFromCatalog = Boolean(controller?.modelProviders) && (!current || Boolean(current.disabled));
  const snapshotCheckedAt = unavailableSelection?.checkedAt;
  const catalogCheckedAt = current?.lastCheckedAt;
  const catalogHasNewerCheck = Boolean(
    snapshotCheckedAt && catalogCheckedAt && Date.parse(catalogCheckedAt) >= Date.parse(snapshotCheckedAt),
  );
  const rememberedUnavailable =
    !followDefault &&
    Boolean(modelID) &&
    Boolean(current) &&
    unavailableSelection?.providerID === normalizedProviderID &&
    unavailableSelection.modelID === modelID &&
    (!currentModels.includes(modelPickerValue(current, modelID)) || !catalogHasNewerCheck);
  const selectionAvailable = followDefault || !modelID || (!providerMissingFromCatalog && !rememberedUnavailable);
  const encode = (id: string, model: string) => JSON.stringify([id, model]);
  const directories = providers
    .filter((provider) => !provider.disabled)
    .map((provider) => {
      const providerKey = normalizeModelProviderID(provider.id);
      const state = open && canRefresh ? refreshStates[providerKey] : undefined;
      return {
        provider,
        providerKey,
        groupDescription: modelProviderQuotaGroupDescription(provider.balance, t),
        refreshState: state,
        models: pickerModels(provider),
      };
    });
  const modelOptions = directories.flatMap(({ provider, providerKey, refreshState, models, groupDescription }) => {
    const group = provider.displayName;
    const groupFields = {
      group,
      groupKey: providerKey,
      groupMeta: <ModelProviderBalanceBadge balance={provider.balance} t={t} compact />,
      groupDescription,
    };
    const loading = Boolean(open && canRefresh && (!refreshState || refreshState.status === "loading"));
    if (loading) {
      const status = t("iaModelRefreshing");
      return [
        {
          ...groupFields,
          action: true,
          alwaysVisible: true,
          value: groupActionValue(provider.id),
          textValue: `${status} ${models.join(" ")} ${provider.displayName}`,
          label: <span className={styles.modelStatus}>{status}</span>,
        },
      ];
    }
    const failed = Boolean(open && canRefresh && refreshState?.status === "error");
    const failedOption = failed
      ? [
          {
            ...groupFields,
            action: true,
            alwaysVisible: true,
            value: groupActionValue(provider.id),
            textValue: `${t("iaModelRefreshRetry")} ${models.join(" ")} ${provider.displayName}`,
            label: (
              <span className={styles.modelStatusError}>
                {models.length ? t("iaModelRefreshStaleRetry") : t("iaModelRefreshRetry")}
              </span>
            ),
          },
        ]
      : [];
    if (!models.length && !failed) {
      return [
        ...failedOption,
        {
          ...groupFields,
          disabled: true,
          value: `${EMPTY_GROUP_PREFIX}${provider.id}`,
          textValue: `${t("iaModelNoModels")} ${provider.displayName}`,
          label: <span className={styles.modelStatus}>{t("iaModelNoModels")}</span>,
        },
      ];
    }
    return [
      ...failedOption,
      ...models.map((model) => {
        const { disabled, tooltip, qualifier } = chatModelOption(t, provider, model);
        const label = modelPickerLabel(t, provider.id, model, provider.openCSGGateway);

        return {
          ...groupFields,
          disabled,
          value: encode(provider.id, model),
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
    ];
  });

  // The persistent “follow agent” option keeps the combobox non-empty even
  // when no provider has a matching model.
  const noMatches =
    search &&
    !modelOptions.some(
      (option) =>
        ("alwaysVisible" in option && option.alwaysVisible) || option.textValue.toLocaleLowerCase().includes(search),
    );

  return (
    <Combobox
      open={open}
      onOpenChange={handleOpenChange}
      onGroupVisible={canRefresh ? handleGroupVisible : undefined}
      onSearchChange={handleSearchChange}
      value={followDefault ? "" : encode(current?.id ?? providerID, modelPickerValue(current, modelID))}
      selectedLabel={
        <ModelOptionLabel
          avatar={current?.avatar}
          icon={current?.avatar ? undefined : <Cpu size={16} />}
          model={selectedModelLabel}
          title=""
          badge={selectionAvailable ? undefined : t("iaModelUnavailableTag")}
        />
      }
      disabled={disabled}
      size="sm"
      triggerClassName={styles.modelTrigger}
      triggerProps={{
        "aria-label": t("iaModelTitle"),
        "aria-description": selectionAvailable
          ? selectedModelLabel
          : `${selectedModelLabel} (${t("iaModelUnavailableTag")})`,
      }}
      triggerTooltip={selectionAvailable ? selectedModelLabel : `${selectedModelLabel} (${t("iaModelUnavailableTag")})`}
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
        ...modelOptions,
      ]}
      onValueChange={async (value) => {
        const actionProviderID = groupActionProviderID(value);
        if (actionProviderID) {
          requestGroupRefresh(actionProviderID, { retry: true });
          return;
        }
        setError("");
        try {
          if (!value) await onFollowDefault();
          else {
            const [id, model] = JSON.parse(value) as [string, string];
            await onChoose(id, model);
          }
        } catch (cause) {
          setError(cause instanceof Error ? cause.message : t("sendFailed"));
          openPicker();
        }
      }}
      footer={
        <div className={styles.menuFooter}>
          {noMatches ? (
            <p className={styles.modelStatus} role="status">
              {t("iaModelEmpty")}
            </p>
          ) : null}
          {!selectionAvailable ? (
            <p className={styles.error} role="status">
              {t("iaModelUnavailable")}
            </p>
          ) : null}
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
                closePicker();
                void controller.sidebarProps.onCreateModelProvider?.({
                  preset: "custom",
                  onConnected: () => openPicker(),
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
