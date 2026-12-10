import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { AuthStatus } from "@/models/auth";
import { isAuthenticated } from "@/models/auth";
import type { AuthEnvironmentDraft } from "@/models/authEnvironment";

const OPENCSG_AUTH_ERROR_CODES = new Set(["authentication_error", "auth_required", "invalid_api_key", "unauthorized"]);

type MarkAuthenticationExpiredOptions = {
  openDialog?: boolean;
};

export type OpenCSGAuthGuard = {
  authenticated: boolean;
  closeDialog: () => void;
  dialogOpen: boolean;
  handleAuthenticationError: (error: unknown, options?: MarkAuthenticationExpiredOptions) => boolean;
  handleRuntimeAuthenticationError: (message: unknown, options?: MarkAuthenticationExpiredOptions) => boolean;
  login: (environment?: AuthEnvironmentDraft) => Promise<void>;
  markAuthenticationExpired: (options?: MarkAuthenticationExpiredOptions) => void;
  // recheck refetches auth status and clears a stale expiration marker when the
  // same account is authenticated again, even if logged_in_at did not change.
  recheck: () => Promise<boolean>;
  requireAuthentication: () => boolean;
};

export type UseOpenCSGAuthGuardArgs = {
  login: (environment?: AuthEnvironmentDraft) => Promise<void>;
  status: AuthStatus;
  recheck?: () => Promise<AuthStatus>;
};

export function useOpenCSGAuthGuard({ login, status, recheck: recheckAuthStatus }: UseOpenCSGAuthGuardArgs): OpenCSGAuthGuard {
  const [dialogOpen, setDialogOpen] = useState(false);
  const [authenticationExpired, setAuthenticationExpired] = useState(false);
  const handledAuthenticationErrorsRef = useRef(new WeakSet<object>());
  const invalidatedLoginAtRef = useRef("");
  const invalidatedBaseURLRef = useRef("");
  const loggedInAtRef = useRef(status.logged_in_at);
  loggedInAtRef.current = status.logged_in_at;
  const baseURLRef = useRef("");
  baseURLRef.current = guardBaseURL(status.base_url || status.opencsg_base_url);
  const authenticated = useMemo(
    () => isAuthenticated(status) && !authenticationExpired,
    [authenticationExpired, status],
  );

  const closeDialog = useCallback(() => {
    handledAuthenticationErrorsRef.current = new WeakSet<object>();
    setDialogOpen(false);
  }, []);

  const markAuthenticationExpired = useCallback((options: MarkAuthenticationExpiredOptions = {}) => {
    invalidatedLoginAtRef.current = loggedInAtRef.current;
    invalidatedBaseURLRef.current = baseURLRef.current;
    setAuthenticationExpired(true);
    if (options.openDialog !== false) {
      setDialogOpen(true);
    }
  }, []);

  const handleAuthenticationError = useCallback(
    (error: unknown, options?: MarkAuthenticationExpiredOptions) => {
      if (!isOpenCSGAuthenticationError(error)) {
        return false;
      }
      const errorObject = error as object;
      if (handledAuthenticationErrorsRef.current.has(errorObject)) {
        if (authenticationExpired && options?.openDialog !== false) {
          setDialogOpen(true);
        }
        return true;
      }
      handledAuthenticationErrorsRef.current.add(errorObject);
      markAuthenticationExpired(options);
      return true;
    },
    [authenticationExpired, markAuthenticationExpired],
  );

  const handleRuntimeAuthenticationError = useCallback(
    (message: unknown, options?: MarkAuthenticationExpiredOptions) => {
      if (!isUnresolvedOpenCSGRuntimeAuthenticationError(message, status)) {
        return false;
      }
      markAuthenticationExpired({ openDialog: options?.openDialog ?? false });
      return true;
    },
    [markAuthenticationExpired, status],
  );

  const recheck = useCallback(async () => {
    if (!recheckAuthStatus) {
      return false;
    }
    try {
      const next = await recheckAuthStatus();
      if (!isAuthenticated(next)) {
        return false;
      }
      const expectedBaseURL = invalidatedBaseURLRef.current;
      const nextBaseURL = guardBaseURL(next.base_url || next.opencsg_base_url);
      if (expectedBaseURL && nextBaseURL && expectedBaseURL !== nextBaseURL) {
        return false;
      }
      invalidatedLoginAtRef.current = "";
      invalidatedBaseURLRef.current = "";
      setAuthenticationExpired(false);
      setDialogOpen(false);
      return true;
    } catch {
      return false;
    }
  }, [recheckAuthStatus]);

  const requireAuthentication = useCallback(() => {
    if (authenticated) {
      return true;
    }
    setDialogOpen(true);
    return false;
  }, [authenticated]);

  useEffect(() => {
    if (!isAuthenticated(status)) {
      return;
    }
    if (!authenticationExpired) {
      setDialogOpen(false);
      return;
    }
    const loggedInAt = status.logged_in_at;
    if (!loggedInAt || loggedInAt === invalidatedLoginAtRef.current) {
      return;
    }
    invalidatedLoginAtRef.current = "";
    setAuthenticationExpired(false);
    setDialogOpen(false);
  }, [authenticationExpired, status]);

  return useMemo(
    () => ({
      authenticated,
      closeDialog,
      dialogOpen,
      handleAuthenticationError,
      handleRuntimeAuthenticationError,
      login,
      markAuthenticationExpired,
      recheck,
      requireAuthentication,
    }),
    [
      authenticated,
      closeDialog,
      dialogOpen,
      handleAuthenticationError,
      handleRuntimeAuthenticationError,
      login,
      markAuthenticationExpired,
      recheck,
      requireAuthentication,
    ],
  );
}

function guardBaseURL(value: string): string {
  return value.trim().replace(/\/+$/, "");
}

export function isOpenCSGAuthenticationError(error: unknown): boolean {
  if (!error || typeof error !== "object") {
    return false;
  }
  const value = error as { code?: unknown; status?: unknown };
  if (value.status === 401) {
    return true;
  }
  return typeof value.code === "string" && OPENCSG_AUTH_ERROR_CODES.has(value.code.trim().toLowerCase());
}

export function isOpenCSGRuntimeAuthenticationError(message: unknown): boolean {
  if (!message || typeof message !== "object") {
    return false;
  }
  const metadata = (message as { metadata?: unknown }).metadata;
  if (!metadata || typeof metadata !== "object") {
    return false;
  }
  const csgclaw = (metadata as Record<string, unknown>).csgclaw;
  if (!csgclaw || typeof csgclaw !== "object") {
    return false;
  }
  const details = csgclaw as Record<string, unknown>;
  const code = typeof details.error_code === "string" ? details.error_code.trim().toLowerCase() : "";
  return details.runtime_error === true && OPENCSG_AUTH_ERROR_CODES.has(code);
}

export function isUnresolvedOpenCSGRuntimeAuthenticationError(message: unknown, status: AuthStatus): boolean {
  if (!isOpenCSGRuntimeAuthenticationError(message)) {
    return false;
  }
  const failedAt = timestampFromUnknown((message as { created_at?: unknown }).created_at);
  const loggedInAt = timestampFromUnknown(status.logged_in_at);
  return failedAt === null || loggedInAt === null || failedAt > loggedInAt;
}

function timestampFromUnknown(value: unknown): number | null {
  if (typeof value !== "string" || !value.trim()) {
    return null;
  }
  const timestamp = Date.parse(value);
  return Number.isFinite(timestamp) ? timestamp : null;
}
