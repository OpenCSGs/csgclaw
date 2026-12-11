import { afterEach, describe, expect, it, vi } from "vitest";
import { pickHostDirectoryRequest } from "@/api/agents";
import {
  pickLocalDirectoryPath,
  nativeDirectoryPickerAvailable,
} from "@/components/business/ProfileControls/runtimeOptionDirectoryPicker";

vi.mock("@/api/agents", () => ({
  pickHostDirectoryRequest: vi.fn(),
}));

describe("runtimeOptionDirectoryPicker", () => {
  const pickHostDirectoryRequestMock = vi.mocked(pickHostDirectoryRequest);

  afterEach(() => {
    pickHostDirectoryRequestMock.mockReset();
    vi.unstubAllGlobals();
    delete (window as Window & { showDirectoryPicker?: unknown }).showDirectoryPicker;
    delete window.csgclawDesktop;
  });

  it("does not offer a native picker on remote web origins", () => {
    vi.stubGlobal("location", new URL("https://sandbox.example.test"));
    expect(nativeDirectoryPickerAvailable()).toBe(false);

    (window as Window & { showDirectoryPicker?: unknown }).showDirectoryPicker = vi.fn();

    expect(nativeDirectoryPickerAvailable()).toBe(false);
  });

  it("tries the native picker on loopback URLs", () => {
    vi.stubGlobal("location", new URL("http://127.0.0.1:18080"));
    expect(nativeDirectoryPickerAvailable()).toBe(true);
  });

  it("reports native picker availability in the desktop runtime", () => {
    vi.stubGlobal("location", new URL("https://sandbox.example.test"));
    window.csgclawDesktop = {} as Window["csgclawDesktop"];

    expect(nativeDirectoryPickerAvailable()).toBe(true);
  });

  it("returns the path selected by the host picker", async () => {
    pickHostDirectoryRequestMock.mockResolvedValue({ status: "selected", path: "/tmp/host-project" });

    await expect(pickLocalDirectoryPath()).resolves.toBe("/tmp/host-project");
  });

  it("returns null when the host picker is canceled", async () => {
    const showDirectoryPicker = vi.fn();
    (window as Window & { showDirectoryPicker?: unknown }).showDirectoryPicker = showDirectoryPicker;
    pickHostDirectoryRequestMock.mockResolvedValue({ status: "canceled" });

    await expect(pickLocalDirectoryPath()).resolves.toBeNull();
    expect(showDirectoryPicker).not.toHaveBeenCalled();
  });

  it("signals that the server directory dialog is needed when the native picker is unavailable", async () => {
    pickHostDirectoryRequestMock.mockResolvedValue({ status: "unavailable" });
    const showDirectoryPicker = vi.fn().mockResolvedValue({ path: "/tmp/browser-project" });
    (window as Window & { showDirectoryPicker?: unknown }).showDirectoryPicker = showDirectoryPicker;

    await expect(pickLocalDirectoryPath()).resolves.toBeUndefined();
    expect(showDirectoryPicker).not.toHaveBeenCalled();
  });

  it("does not fall back to the browser picker when the host picker rejects", async () => {
    const showDirectoryPicker = vi.fn().mockResolvedValue({ path: "/tmp/browser-project" });
    (window as Window & { showDirectoryPicker?: unknown }).showDirectoryPicker = showDirectoryPicker;
    pickHostDirectoryRequestMock.mockRejectedValue(new Error("host picker failed"));

    await expect(pickLocalDirectoryPath()).rejects.toThrow("host picker failed");
    expect(showDirectoryPicker).not.toHaveBeenCalled();
  });
});
