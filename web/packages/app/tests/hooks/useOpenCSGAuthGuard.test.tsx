import { act, renderHook } from "@testing-library/react";
import { fetchAuthStatus } from "@/api/auth";
import type { AuthStatus } from "@/models/auth";
import { emptyAuthStatus } from "@/models/auth";
import {
  isOpenCSGAuthenticationError,
  isOpenCSGRuntimeAuthenticationError,
  isUnresolvedOpenCSGRuntimeAuthenticationError,
  useOpenCSGAuthGuard,
} from "@/hooks/workspace/useOpenCSGAuthGuard";

vi.mock("@/api/auth", () => ({ fetchAuthStatus: vi.fn() }));

const runtimeError = {
  created_at: "2026-09-16T08:10:00Z",
  metadata: { csgclaw: { error_code: "authentication_error", runtime_error: true } },
};

beforeEach(() => {
  vi.mocked(fetchAuthStatus).mockReset();
});

function authenticatedStatus(loggedInAt: string): AuthStatus {
  return {
    ...emptyAuthStatus(),
    authenticated: true,
    logged_in_at: loggedInAt,
  };
}

describe("useOpenCSGAuthGuard", () => {
  it("opens reauthorization when a background auth failure is retried explicitly", async () => {
    vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: false });
    const error = { status: 401 };
    const { result } = renderHook(() =>
      useOpenCSGAuthGuard({ login: vi.fn(), status: authenticatedStatus("2026-10-14T00:00:00Z") }),
    );
    await act(async () => {
      await result.current.handleAuthenticationError(error, { openDialog: false });
    });
    expect(result.current.dialogOpen).toBe(false);
    await act(async () => {
      await result.current.handleAuthenticationError(error);
    });
    expect(result.current.dialogOpen).toBe(true);
  });

  it("opens the shared login dialog when authentication is required", () => {
    const login = vi.fn(async () => {});
    const { result, rerender } = renderHook(
      ({ status }: { status: AuthStatus }) => useOpenCSGAuthGuard({ login, status }),
      { initialProps: { status: emptyAuthStatus() } },
    );

    act(() => {
      expect(result.current.requireAuthentication()).toBe(false);
    });

    expect(result.current.authenticated).toBe(false);
    expect(result.current.dialogOpen).toBe(true);

    rerender({ status: authenticatedStatus("2026-09-15T08:00:00Z") });
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);
  });

  it("keeps an expired session invalid until a new login is observed", async () => {
    vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: false });
    const initialStatus = authenticatedStatus("2026-09-15T08:00:00Z");
    const login = vi.fn(async () => {});
    const { result, rerender } = renderHook(
      ({ status }: { status: AuthStatus }) => useOpenCSGAuthGuard({ login, status }),
      { initialProps: { status: initialStatus } },
    );

    const authenticationError = { status: 401 };
    await act(async () => {
      expect(await result.current.handleAuthenticationError(authenticationError)).toBe(true);
    });

    expect(result.current.authenticated).toBe(false);
    expect(result.current.dialogOpen).toBe(true);

    rerender({ status: { ...initialStatus } });
    expect(result.current.authenticated).toBe(false);

    rerender({ status: authenticatedStatus("2026-09-15T08:05:00Z") });
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);

    await act(async () => {
      expect(await result.current.handleAuthenticationError(authenticationError)).toBe(false);
    });
    expect(fetchAuthStatus).toHaveBeenCalledTimes(1);
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);
  });

  it("handles the same authentication error again after the dialog is closed", async () => {
    const login = vi.fn(async () => {});
    const { result } = renderHook(() => useOpenCSGAuthGuard({ login, status: emptyAuthStatus() }));
    const authenticationError = { status: 401 };

    await act(async () => {
      expect(await result.current.handleAuthenticationError(authenticationError)).toBe(true);
    });
    expect(result.current.dialogOpen).toBe(true);

    act(() => result.current.closeDialog());
    expect(result.current.dialogOpen).toBe(false);

    await act(async () => {
      expect(await result.current.handleAuthenticationError(authenticationError)).toBe(true);
    });
    expect(result.current.dialogOpen).toBe(true);
  });

  it("recognizes API and runtime authentication failures", () => {
    expect(isOpenCSGAuthenticationError({ code: "AUTH_REQUIRED" })).toBe(true);
    expect(isOpenCSGAuthenticationError({ status: 401 })).toBe(true);
    expect(isOpenCSGAuthenticationError({ status: 403 })).toBe(false);
    expect(
      isOpenCSGRuntimeAuthenticationError({
        metadata: {
          csgclaw: {
            error_code: "invalid_api_key",
            runtime_error: true,
          },
        },
      }),
    ).toBe(true);
  });

  it("keeps only runtime authentication failures newer than the last login unresolved", () => {
    const status = authenticatedStatus("2026-09-16T08:05:00Z");

    expect(isUnresolvedOpenCSGRuntimeAuthenticationError(runtimeError, status)).toBe(true);
    expect(
      isUnresolvedOpenCSGRuntimeAuthenticationError({ ...runtimeError, created_at: "2026-09-16T08:00:00Z" }, status),
    ).toBe(false);
  });

  it.each(["authentication_error", "invalid_api_key", "unauthorized", "auth_required"])(
    "keeps sending after a model reports %s with an active OpenCSG login",
    async (code) => {
      vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: true });
      const status = authenticatedStatus("2026-09-16T08:05:00Z");
      const { result } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));

      await act(async () => {
        result.current.handleRuntimeAuthenticationError({
          ...runtimeError,
          metadata: { csgclaw: { runtime_error: true, error_code: code } },
        });
      });

      expect(fetchAuthStatus).toHaveBeenCalledOnce();
      expect(result.current.authenticated).toBe(true);
      expect(result.current.requireAuthentication()).toBe(true);
      expect(result.current.dialogOpen).toBe(false);
    },
  );

  it("leaves an API 401 available to the caller when the account is still signed in", async () => {
    vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: true });
    const status = authenticatedStatus("2026-09-16T08:05:00Z");
    const { result } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));
    await act(async () => {
      expect(await result.current.handleAuthenticationError({ status: 401 })).toBe(false);
    });
    expect(fetchAuthStatus).toHaveBeenCalledOnce();
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);
  });

  it("preserves the login when the status check fails or returns an incomplete response", async () => {
    vi.mocked(fetchAuthStatus)
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({})
      .mockResolvedValueOnce({ authenticated: "false" });
    const status = authenticatedStatus("2026-09-16T08:05:00Z");
    const { result } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));
    for (let i = 0; i < 3; i++) {
      await act(async () => {
        expect(await result.current.handleAuthenticationError({ status: 401 })).toBe(false);
      });
    }
    expect(fetchAuthStatus).toHaveBeenCalledTimes(3);
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);
  });

  it("ignores a delayed sign-out response for a previous login", async () => {
    let resolve!: (status: unknown) => void;
    vi.mocked(fetchAuthStatus).mockReturnValueOnce(new Promise((done) => (resolve = done)));
    const { result, rerender } = renderHook((status) => useOpenCSGAuthGuard({ login: vi.fn(), status }), {
      initialProps: authenticatedStatus("2026-09-16T08:05:00Z"),
    });
    const pending = result.current.handleAuthenticationError({ status: 401 });
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);
    rerender(authenticatedStatus("2026-09-16T08:11:00Z"));
    await act(async () => {
      resolve({ authenticated: false });
      expect(await pending).toBe(false);
    });
    expect(result.current.authenticated).toBe(true);
    expect(result.current.dialogOpen).toBe(false);
  });

  it("times out a stalled check, keeps the login and checks again on a new failure", async () => {
    vi.useFakeTimers();
    try {
      vi.mocked(fetchAuthStatus)
        .mockImplementationOnce(
          (signal) =>
            new Promise((_, reject) => {
              signal?.addEventListener("abort", () => reject(signal.reason), { once: true });
            }),
        )
        .mockResolvedValueOnce({ authenticated: false });
      const status = authenticatedStatus("2026-09-16T08:05:00Z");
      const { result } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));
      const pending = result.current.handleAuthenticationError({ status: 401 });
      await vi.advanceTimersByTimeAsync(5_000);
      expect(await pending).toBe(false);
      expect(result.current.authenticated).toBe(true);
      expect(result.current.dialogOpen).toBe(false);

      await act(async () => {
        expect(await result.current.handleAuthenticationError({ status: 401 })).toBe(true);
      });
      expect(fetchAuthStatus).toHaveBeenCalledTimes(2);
      expect(result.current.dialogOpen).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("stops waiting for a cancelled send while a background check continues silently", async () => {
    let resolve!: (status: unknown) => void;
    vi.mocked(fetchAuthStatus).mockReturnValueOnce(new Promise((done) => (resolve = done)));
    const status = authenticatedStatus("2026-09-16T08:05:00Z");
    const { result } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));
    const controller = new AbortController();
    const pending = result.current.handleAuthenticationError({ status: 401 }, { signal: controller.signal });
    result.current.handleRuntimeAuthenticationError(runtimeError);
    controller.abort();
    expect(await pending).toBe(false);
    expect(result.current.authenticated).toBe(true);

    await act(async () => resolve({ authenticated: false }));
    expect(fetchAuthStatus).toHaveBeenCalledOnce();
    expect(result.current.authenticated).toBe(false);
    expect(result.current.dialogOpen).toBe(false);
  });

  it("ignores a previously checked 401 after the user signs out", async () => {
    vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: true });
    const error = { status: 401 };
    const { result, rerender } = renderHook((status) => useOpenCSGAuthGuard({ login: vi.fn(), status }), {
      initialProps: authenticatedStatus("2026-09-16T08:05:00Z"),
    });
    await act(async () => {
      expect(await result.current.handleAuthenticationError(error)).toBe(false);
    });
    rerender(emptyAuthStatus());
    await act(async () => {
      expect(await result.current.handleAuthenticationError(error)).toBe(false);
    });
    expect(result.current.dialogOpen).toBe(false);
    expect(fetchAuthStatus).toHaveBeenCalledOnce();
    act(() => {
      expect(result.current.requireAuthentication()).toBe(false);
    });
    expect(result.current.dialogOpen).toBe(true);
  });

  it("checks concurrent runtime errors once and prompts on the next action after confirmed sign-out", async () => {
    vi.mocked(fetchAuthStatus).mockResolvedValue({ authenticated: false });
    const status = authenticatedStatus("2026-09-16T08:05:00Z");
    const { result } = renderHook(() => useOpenCSGAuthGuard({ login: vi.fn(), status }));

    await act(async () => {
      result.current.handleRuntimeAuthenticationError(runtimeError);
      result.current.handleRuntimeAuthenticationError({ ...runtimeError, id: "another-error" });
    });

    expect(fetchAuthStatus).toHaveBeenCalledOnce();
    expect(result.current.authenticated).toBe(false);
    expect(result.current.dialogOpen).toBe(false);
    act(() => {
      expect(result.current.requireAuthentication()).toBe(false);
    });
    expect(result.current.dialogOpen).toBe(true);
  });
});
