import type { ComponentType } from "react";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { RouteChunkRecoveryEnvironment } from "@/routes/loadRouteModule";
import { recoverableDialogPage } from "./recoverableDialogPage";

const chunkError = () => new TypeError("Failed to fetch dynamically imported module: /assets/SettingsPage-old.js");

function deferredImport() {
  let reject: (error: unknown) => void = () => {};
  const promise = new Promise<{ default: ComponentType }>((_, rejectPromise) => {
    reject = rejectPromise;
  });
  return { promise, reject };
}

function recoveryEnvironment() {
  return {
    clearRetryMarker: vi.fn<() => void>(),
    getRetryMarker: vi.fn<() => string | null>(() => null),
    reload: vi.fn<() => void>(),
    setRetryMarker: vi.fn<(marker: string) => void>(),
  } satisfies RouteChunkRecoveryEnvironment;
}

describe("recoverableDialogPage", () => {
  it("does not reload after the dialog closes and retries when it reopens", async () => {
    const firstLoad = deferredImport();
    const secondLoad = deferredImport();
    const importer = vi.fn().mockReturnValueOnce(firstLoad.promise).mockReturnValueOnce(secondLoad.promise);
    const environment = recoveryEnvironment();
    const SettingsPage = recoverableDialogPage("settings", importer, environment);

    const firstOpen = render(<SettingsPage />);
    firstOpen.unmount();
    firstLoad.reject(chunkError());
    await firstLoad.promise.catch(() => undefined);
    await Promise.resolve();
    expect(environment.reload).not.toHaveBeenCalled();
    expect(environment.setRetryMarker).not.toHaveBeenCalled();

    render(<SettingsPage />);
    expect(importer).toHaveBeenCalledTimes(2);
    secondLoad.reject(chunkError());
    await vi.waitFor(() => expect(environment.reload).toHaveBeenCalledOnce());
  });

  it("reuses the loaded page when the dialog opens again", async () => {
    const importer = vi.fn(async () => ({ default: () => <p>Settings</p> }));
    const SettingsPage = recoverableDialogPage("settings", importer, recoveryEnvironment());

    const firstOpen = render(<SettingsPage />);
    expect(await screen.findByText("Settings")).toBeTruthy();
    firstOpen.unmount();

    render(<SettingsPage />);
    expect(screen.getByText("Settings")).toBeTruthy();
    expect(importer).toHaveBeenCalledOnce();
  });
});
