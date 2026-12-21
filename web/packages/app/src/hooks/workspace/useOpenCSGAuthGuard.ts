import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { fetchAuthStatus } from "@/api/auth";
import type { AuthStatus } from "@/models/auth";
import { isAuthenticated } from "@/models/auth";
import type { AuthEnvironmentDraft } from "@/models/authEnvironment";

const OPENCSG_AUTH_ERROR_CODES = new Set(["authentication_error", "auth_required", "invalid_api_key", "unauthorized"]);
const SESSION_CHECK_TIMEOUT_MS = 5_000;

type AuthenticationErrorOptions = {
  openDialog?: boolean;
  signal?: AbortSignal;
};

export type OpenCSGAuthGuard = {
  authenticated: boolean;
  closeDialog: () => void;
  dialogOpen: boolean;
  handleAuthenticationError: (error: unknown, options?: AuthenticationErrorOptions) => Promise<boolean>;
  handleRuntimeAuthenticationError: (message: unknown) => void;
  login: (environment?: AuthEnvironmentDraft) => Promise<void>;
  requireAuthentication: () => boolean;
};

export type UseOpenCSGAuthGuardArgs = {
  login: (environment?: AuthEnvironmentDraft) => Promise<void>;
  status: AuthStatus;
};

async function confirmSignedOut(): Promise<boolean> {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), SESSION_CHECK_TIMEOUT_MS);
  try {
    const status = await fetchAuthStatus(controller.signal);
    return typeof status === "object" && status !== null && "authenticated" in status && status.authenticated === false;
  } catch {
    return false;
  } finally {
    clearTimeout(timeout);
  }
}

// Cancelling a send only stops that caller from waiting on the shared request.
function waitForSessionCheck(check: Promise<boolean>, signal?: AbortSignal): Promise<boolean> {
  if (!signal) return check;
  if (signal.aborted) return Promise.resolve(false);
  return new Promise((resolve) => {
    const cancel = () => resolve(false);
    signal.addEventListener("abort", cancel, { once: true });
    void check.then((signedOut) => {
      signal.removeEventListener("abort", cancel);
      resolve(signedOut);
    });
  });
}

export function useOpenCSGAuthGuard({ login, status }: UseOpenCSGAuthGuardArgs): OpenCSGAuthGuard {
  const [dialogOpen, setDialogOpen] = useState(false);
  const [expiredLoginAt, setExpiredLoginAt] = useState<string | null>(null);
  const handledAuthenticationErrorsRef = useRef(new WeakSet<object>());
  const pendingCheck = useRef<Promise<boolean> | null>(null);
  const loggedInAt = isAuthenticated(status) ? status.logged_in_at : null;
  const loggedInAtRef = useRef(loggedInAt);
  loggedInAtRef.current = loggedInAt;
  const authenticated = loggedInAt !== null && loggedInAt !== expiredLoginAt;

  const closeDialog = useCallback(() => {
    setDialogOpen(false);
  }, []);

  useEffect(() => {
    pendingCheck.current = null;
    setExpiredLoginAt(null);
    if (loggedInAt !== null) setDialogOpen(false);
  }, [loggedInAt]);

  // A gateway or a model provider can reject a request while the OpenCSG login is still valid.
  const checkSessionExpired = useCallback(
    async (signal?: AbortSignal) => {
      if (signal?.aborted || loggedInAtRef.current !== loggedInAt) return false;
      if (!authenticated) return true;
      if (!pendingCheck.current) {
        const check = confirmSignedOut().finally(() => {
          if (pendingCheck.current === check) pendingCheck.current = null;
        });
        pendingCheck.current = check;
      }
      const signedOut = await waitForSessionCheck(pendingCheck.current, signal);
      if (!signedOut || signal?.aborted || loggedInAtRef.current !== loggedInAt) return false;
      setExpiredLoginAt(loggedInAt);
      return true;
    },
    [authenticated, loggedInAt],
  );

  const handleAuthenticationError = useCallback(
    async (error: unknown, { openDialog = true, signal }: AuthenticationErrorOptions = {}) => {
      if (!isOpenCSGAuthenticationError(error)) return false;
      // Query observers can replay the same error when the user signs out.
      if (handledAuthenticationErrorsRef.current.has(error)) return false;
      if (authenticated) handledAuthenticationErrorsRef.current.add(error);
      if (!(await checkSessionExpired(signal))) return false;
      if (openDialog) setDialogOpen(true);
      else handledAuthenticationErrorsRef.current.delete(error);
      return true;
    },
    [authenticated, checkSessionExpired],
  );

  const handleRuntimeAuthenticationError = useCallback(
    (message: unknown) => {
      if (isUnresolvedOpenCSGRuntimeAuthenticationError(message, status)) {
        void checkSessionExpired();
      }
    },
    [status, checkSessionExpired],
  );

  const requireAuthentication = useCallback(() => {
    if (authenticated) return true;
    setDialogOpen(true);
    return false;
  }, [authenticated]);

  return useMemo(
    () => ({
      authenticated,
      closeDialog,
      dialogOpen,
      handleAuthenticationError,
      handleRuntimeAuthenticationError,
      login,
      requireAuthentication,
    }),
    [
      authenticated,
      closeDialog,
      dialogOpen,
      handleAuthenticationError,
      handleRuntimeAuthenticationError,
      login,
      requireAuthentication,
    ],
  );
}

export function isOpenCSGAuthenticationError(error: unknown): error is object {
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
