import { act, renderHook } from "@testing-library/react";
import { useState } from "react";
import type { AuthStatus } from "@/models/auth";
import { useOpenCSGAuthGuard } from "./useOpenCSGAuthGuard";

function authStatus(overrides: Partial<AuthStatus> = {}): AuthStatus {
  return {
    authenticated: true,
    user_id: "user-1",
    user_uuid: "uuid-1",
    name: "User",
    avatar: "",
    opencsg_base_url: "https://hub.example/",
    base_url: "https://hub.example",
    ai_gateway_base_url: "",
    portal_url: "",
    logged_in_at: "2026-12-01T00:00:00Z",
    ...overrides,
  };
}

function setup(initial: AuthStatus, recheck: () => Promise<AuthStatus>) {
  return renderHook(() => {
    const [status, setStatus] = useState(initial);
    const guard = useOpenCSGAuthGuard({ login: async () => undefined, status, recheck });
    return { guard, setStatus };
  });
}

describe("useOpenCSGAuthGuard recheck", () => {
  it("recovers when the backend is authenticated with the same logged_in_at", async () => {
    const { result } = setup(authStatus(), async () => authStatus());

    act(() => result.current.guard.markAuthenticationExpired());
    expect(result.current.guard.authenticated).toBe(false);
    expect(result.current.guard.dialogOpen).toBe(true);

    let recovered = false;
    await act(async () => {
      recovered = await result.current.guard.recheck();
    });

    expect(recovered).toBe(true);
    expect(result.current.guard.authenticated).toBe(true);
    expect(result.current.guard.dialogOpen).toBe(false);
  });

  it("does not clear the expiration when the backend is still unauthenticated", async () => {
    const { result } = setup(authStatus(), async () =>
      authStatus({ authenticated: false, user_id: "", logged_in_at: "" }),
    );

    act(() => result.current.guard.markAuthenticationExpired());
    let recovered = true;
    await act(async () => {
      recovered = await result.current.guard.recheck();
    });

    expect(recovered).toBe(false);
    expect(result.current.guard.authenticated).toBe(false);
    expect(result.current.guard.dialogOpen).toBe(true);
  });

  it("does not clear the expiration for a different OpenCSG base URL", async () => {
    const { result } = setup(authStatus(), async () => authStatus({ base_url: "https://other.example" }));

    act(() => result.current.guard.markAuthenticationExpired());
    let recovered = true;
    await act(async () => {
      recovered = await result.current.guard.recheck();
    });

    expect(recovered).toBe(false);
    expect(result.current.guard.authenticated).toBe(false);
  });
});
