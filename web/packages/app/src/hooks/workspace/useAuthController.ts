import { createUUID } from "@/shared/lib/uuid";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { beginAuthLogin, fetchAuthStatus, logoutAuth } from "@/api/auth";
import { apiErrorCode, errorMessage } from "@/api/client";
import { emptyAuthStatus, isAuthenticated, normalizeAuthStatus, normalizeLoginResponse } from "@/models/auth";
import type { AuthStatus } from "@/models/auth";
import {
  authEnvironmentDisplayLabel,
  authEnvironmentDraftFromStatus,
  authEnvironmentLoginPayload,
  defaultAuthEnvironmentDraft,
  resolveAuthEnvironmentDraft,
} from "@/models/authEnvironment";
import type { AuthEnvironmentDraft } from "@/models/authEnvironment";
import type { TranslateFn } from "@/models/conversations";
import { RELAY_PUBLICATIONS_CHANGED_EVENT } from "@/shared/constants/relay";
import { avatarFallbackText } from "@/shared/avatar";
import { relayLoginKey, saveRelayLogin, takeRelayLogin, type RelayLoginDraft } from "@/shared/storage/relayLogin";
import { prepareOAuthNavigation } from "@/shared/platform/externalNavigation";
import { readStoredAuthEnvironmentDraft, writeStoredAuthEnvironmentDraft } from "@/shared/storage/authEnvironment";
import { workspaceQueryKeys } from "./workspaceQueries";

const AUTH_LOGIN_PENDING_STORAGE_KEY = "csgclaw.auth.loginPending";
const LOGIN_POLL_INTERVAL_MS = 2000;
const LOGIN_POLL_TIMEOUT_MS = 120000;
const ENVIRONMENT_QUERY_NAMES = new Set([
  "bootstrap-config",
  "hub-templates",
  "hub-template",
  "hub-workspace",
  "hub-workspace-file",
  "official-skills",
  "model-providers",
  "agent-profile-models",
]);

export type AuthNotice = {
  id: string;
  avatar?: string;
  avatarFallback: string;
  title: string;
  message: string;
  type: "login" | "logout";
  tone: "success";
};

export type AuthController = {
  environment: AuthEnvironmentDraft;
  busy: boolean;
  loggingOut: boolean;
  dismissNotice: () => void;
  error: string;
  login: (environment?: AuthEnvironmentDraft) => Promise<void>;
  logout: () => Promise<boolean>;
  notice: AuthNotice | null;
  pending: boolean;
  setEnvironment: (environment: AuthEnvironmentDraft) => void;
  status: AuthStatus;
  statusLoading: boolean;
};

export function useAuthController(t: TranslateFn): AuthController {
  const queryClient = useQueryClient();
  const callbackResultHandled = useRef(false);
  const [busyAction, setBusyAction] = useState<"login" | "logout" | "">("");
  const [authError, setAuthError] = useState("");
  const [authNotice, setAuthNotice] = useState<AuthNotice | null>(null);
  const [loginPending, setLoginPending] = useState(false);
  const [selectedEnvironment, setSelectedEnvironment] = useState<AuthEnvironmentDraft>(readStoredAuthEnvironmentDraft);
  const environmentFingerprintRef = useRef("");
  const loginBaselineRef = useRef("");

  const statusQuery = useQuery({
    queryKey: workspaceQueryKeys.authStatus(),
    queryFn: fetchNormalizedAuthStatus,
    retry: 0,
  });

  const status = useMemo(() => statusQuery.data ?? emptyAuthStatus(), [statusQuery.data]);
  const environment = useMemo(
    () => authEnvironmentDraftFromStatus(status, selectedEnvironment),
    [selectedEnvironment, status],
  );

  const setEnvironment = useCallback((next: AuthEnvironmentDraft) => {
    setSelectedEnvironment(resolveAuthEnvironmentDraft(next));
  }, []);

  const dismissNotice = useCallback(() => setAuthNotice(null), []);

  const setStatus = useCallback(
    (next: AuthStatus) => {
      queryClient.setQueryData(workspaceQueryKeys.authStatus(), next);
    },
    [queryClient],
  );

  const resetEnvironmentQueries = useCallback(async () => {
    await queryClient.resetQueries({
      predicate: (query) => {
        const [scope, name] = query.queryKey;
        return scope === "workspace" && typeof name === "string" && ENVIRONMENT_QUERY_NAMES.has(name);
      },
    });
  }, [queryClient]);

  const refreshStatus = useCallback(async () => {
    return queryClient.fetchQuery({
      queryKey: workspaceQueryKeys.authStatus(),
      queryFn: fetchNormalizedAuthStatus,
      retry: 0,
      staleTime: 0,
    });
  }, [queryClient]);

  useEffect(() => {
    const refreshOnReturn = () => {
      // OAuth may finish in another window while this page stays mounted.
      // The status query owns any error shown for a failed refresh.
      void refreshStatus().catch(() => undefined);
    };
    const refreshWhenVisible = () => {
      if (document.visibilityState === "visible") refreshOnReturn();
    };
    window.addEventListener("focus", refreshOnReturn);
    document.addEventListener("visibilitychange", refreshWhenVisible);
    return () => {
      window.removeEventListener("focus", refreshOnReturn);
      document.removeEventListener("visibilitychange", refreshWhenVisible);
    };
  }, [refreshStatus]);

  const login = useCallback(
    async (requestedEnvironment?: AuthEnvironmentDraft) => {
      if (busyAction) {
        return;
      }
      setBusyAction("login");
      setAuthError("");
      loginBaselineRef.current = status.logged_in_at;
      clearPendingAuthLogin();
      setLoginPending(false);
      const navigation = prepareOAuthNavigation("opencsg-auth", { newTab: true });
      try {
        const nextEnvironment = resolveAuthEnvironmentDraft(requestedEnvironment ?? environment);
        setSelectedEnvironment(nextEnvironment);
        writeStoredAuthEnvironmentDraft(nextEnvironment);
        const payload = authEnvironmentLoginPayload(nextEnvironment);
        const loginResp = normalizeLoginResponse(await beginAuthLogin(window.location.href, payload));
        if (!loginResp.login_url) {
          throw new Error(t("csghubLoginURLMissing"));
        }
        saveRelayLogin(queryClient.getQueryData<RelayLoginDraft | null>(relayLoginKey));
        markPendingAuthLogin();
        setLoginPending(true);
        if (!(await navigation.open(loginResp.login_url))) {
          throw new Error(t("csghubLoginFailed"));
        }
      } catch (err) {
        navigation.close();
        saveRelayLogin(null);
        clearPendingAuthLogin();
        setLoginPending(false);
        setAuthError(authErrorMessage(err, t("csghubLoginFailed")));
      } finally {
        setBusyAction("");
      }
    },
    [busyAction, environment, queryClient, status.logged_in_at, t],
  );

  const refreshRelayPublications = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: ["relay-publication"] });
    window.dispatchEvent(new Event(RELAY_PUBLICATIONS_CHANGED_EVENT));
  }, [queryClient]);

  const logout = useCallback(async () => {
    if (busyAction) {
      return false;
    }
    setBusyAction("logout");
    setAuthError("");
    const userLabel = status.user_id || status.user_uuid || t("csghubSignedIn");
    const avatar = status.avatar;
    const avatarFallback = avatarFallbackText(status.user_id, status.user_uuid, t("csghubSignedIn"));
    try {
      const next = normalizeAuthStatus(await logoutAuth());
      setStatus(next);
      await resetEnvironmentQueries();
      clearPendingAuthLogin();
      setAuthNotice({
        id: `auth-logout-complete-${createUUID()}`,
        avatar,
        avatarFallback,
        title: t("csghubSignedOut"),
        message: t("csghubLogoutCompleted", { user: userLabel }),
        type: "logout",
        tone: "success",
      });
      setLoginPending(false);
      return true;
    } catch (err) {
      setAuthError(
        apiErrorCode(err) === "drive_unmount_failed"
          ? t("errors.drive_unmount_failed")
          : apiErrorCode(err) === "relay_disconnect_before_account_change_failed"
            ? t("errors.relay_disconnect_before_account_change_failed")
            : errorMessage(err, t("csghubLogoutFailed")),
      );
      refreshRelayPublications();
      return false;
    } finally {
      setBusyAction("");
    }
  }, [
    busyAction,
    refreshRelayPublications,
    resetEnvironmentQueries,
    setStatus,
    status.user_id,
    status.user_uuid,
    status.avatar,
    t,
  ]);

  useEffect(() => {
    writeStoredAuthEnvironmentDraft(environment);
  }, [environment]);

  useEffect(() => {
    if (callbackResultHandled.current) {
      return;
    }
    callbackResultHandled.current = true;

    const callbackResult = consumeAuthCallbackResult();
    if (callbackResult.result === "success") {
      const draft = takeRelayLogin();
      if (draft) queryClient.setQueryData(relayLoginKey, draft);
      markPendingAuthLogin();
      setLoginPending(false);
      return;
    }
    if (callbackResult.result !== "failed") {
      return;
    }
    saveRelayLogin(null);
    clearPendingAuthLogin();
    setLoginPending(false);
    setAuthError(
      callbackResult.reason === "drive_unmount_failed"
        ? t("errors.drive_unmount_failed")
        : callbackResult.reason === "relay_disconnect_before_account_change_failed"
          ? t("errors.relay_disconnect_before_account_change_failed")
          : callbackResult.reason === "invalid_callback"
            ? t("csghubCallbackInvalid")
            : t("csghubCallbackUnavailable"),
    );
  }, [queryClient, t]);

  useEffect(() => {
    if (!statusQuery.isFetched) {
      return;
    }
    const fingerprint = [
      status.authenticated ? "authenticated" : "anonymous",
      status.user_uuid || status.user_id || "",
      status.opencsg_base_url || "",
      status.base_url || "",
      status.ai_gateway_base_url || "",
      status.logged_in_at || "",
    ].join("|");
    if (environmentFingerprintRef.current === fingerprint) {
      return;
    }
    if (environmentFingerprintRef.current) refreshRelayPublications();
    environmentFingerprintRef.current = fingerprint;
    void resetEnvironmentQueries();
  }, [refreshRelayPublications, resetEnvironmentQueries, status, statusQuery.isFetched]);

  useEffect(() => {
    if (!loginPending) {
      return undefined;
    }
    const startedAt = Date.now();
    let cancelled = false;

    async function pollStatus() {
      try {
        const next = await refreshStatus();
        if (cancelled) {
          return;
        }
        if (isAuthenticated(next) && (!loginBaselineRef.current || next.logged_in_at !== loginBaselineRef.current)) {
          setLoginPending(false);
          setAuthError("");
          return;
        }
      } catch (_) {
        // Keep polling until timeout; transient callback timing is expected.
      }
      if (!cancelled && Date.now() - startedAt >= LOGIN_POLL_TIMEOUT_MS) {
        clearPendingAuthLogin();
        setLoginPending(false);
        setAuthError(t("csghubLoginTimedOut"));
      }
    }

    const firstPoll = window.setTimeout(pollStatus, 1000);
    const interval = window.setInterval(pollStatus, LOGIN_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      window.clearTimeout(firstPoll);
      window.clearInterval(interval);
    };
  }, [loginPending, refreshStatus, t]);

  useEffect(() => {
    if (!isAuthenticated(status) || !consumePendingAuthLogin()) {
      return;
    }
    const user = status.user_id || status.user_uuid || t("csghubSignedIn");
    const environment = authNoticeEnvironmentLabel(status, t);
    void resetEnvironmentQueries();
    setLoginPending(false);
    setAuthError("");
    setAuthNotice({
      id: `auth-login-complete-${createUUID()}`,
      avatar: status.avatar,
      avatarFallback: avatarFallbackText(status.user_id, status.user_uuid, t("csghubSignedIn")),
      title: t("csghubSignedIn"),
      message: environment
        ? t("csghubLoginEnvironmentCompleted", { user, environment })
        : t("csghubLoginCompleted", { user }),
      type: "login",
      tone: "success",
    });
  }, [resetEnvironmentQueries, status, t]);

  return {
    environment,
    busy: Boolean(busyAction),
    loggingOut: busyAction === "logout",
    dismissNotice,
    error: authError || (statusQuery.isError ? authErrorMessage(statusQuery.error, t("csghubStatusFailed")) : ""),
    login,
    logout,
    notice: authNotice,
    pending: loginPending,
    setEnvironment,
    status,
    statusLoading: statusQuery.isPending,
  };
}

async function fetchNormalizedAuthStatus(): Promise<AuthStatus> {
  return normalizeAuthStatus(await fetchAuthStatus());
}

function authErrorMessage(error: unknown, fallback: string): string {
  return error instanceof TypeError ? fallback : errorMessage(error, fallback);
}

function markPendingAuthLogin() {
  try {
    window.sessionStorage.setItem(AUTH_LOGIN_PENDING_STORAGE_KEY, "1");
  } catch (_) {
    // Session storage can be unavailable in restricted browser contexts.
  }
}

function clearPendingAuthLogin() {
  try {
    window.sessionStorage.removeItem(AUTH_LOGIN_PENDING_STORAGE_KEY);
  } catch (_) {
    // Session storage can be unavailable in restricted browser contexts.
  }
}

function consumePendingAuthLogin(): boolean {
  try {
    const pending = window.sessionStorage.getItem(AUTH_LOGIN_PENDING_STORAGE_KEY) === "1";
    if (pending) {
      window.sessionStorage.removeItem(AUTH_LOGIN_PENDING_STORAGE_KEY);
    }
    return pending;
  } catch (_) {
    return false;
  }
}

function consumeAuthCallbackResult(): { reason: string; result: "failed" | "success" | "" } {
  try {
    const current = new URL(window.location.href);
    let result: "failed" | "success" | "" = "";
    let reason = "";

    const searchResult = current.searchParams.get("auth_result");
    if (searchResult === "failed" || searchResult === "success") {
      result = searchResult;
      reason = searchResult === "failed" ? current.searchParams.get("auth_reason") || "account_sync_failed" : "";
      current.searchParams.delete("auth_result");
      current.searchParams.delete("auth_reason");
    }

    if (current.hash.includes("?")) {
      const [path, rawQuery = ""] = current.hash.slice(1).split("?", 2);
      const query = new URLSearchParams(rawQuery);
      const hashResult = query.get("auth_result");
      if (hashResult === "failed" || hashResult === "success") {
        result = hashResult;
        reason = hashResult === "failed" ? query.get("auth_reason") || "account_sync_failed" : "";
        query.delete("auth_result");
        query.delete("auth_reason");
        const nextQuery = query.toString();
        current.hash = nextQuery ? `${path}?${nextQuery}` : path;
      }
    }

    if (result) {
      window.history.replaceState(window.history.state, "", current.toString());
    }
    return { reason, result };
  } catch (_) {
    return { reason: "", result: "" };
  }
}

function authNoticeEnvironmentLabel(status: AuthStatus, t: TranslateFn): string {
  const customLabel = t("csghubEnvCustom");
  const label = authEnvironmentDisplayLabel(authEnvironmentDraftFromStatus(status), customLabel);
  const defaultLabel = authEnvironmentDisplayLabel(defaultAuthEnvironmentDraft(), customLabel);
  return label && label !== defaultLabel ? label : "";
}
