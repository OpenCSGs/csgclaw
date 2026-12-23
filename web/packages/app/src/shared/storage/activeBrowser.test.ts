import { activeBrowser } from "./activeBrowser";

it("keeps live browser selection separate across rooms and users in this tab", () => {
  activeBrowser("alice:one", "browser-a");
  activeBrowser("alice:two", "browser-b");
  expect(activeBrowser("alice:one")).toBe("browser-a");
  expect(activeBrowser("alice:two")).toBe("browser-b");
  expect(activeBrowser("bob:one")).toBeNull();
});

it("does not block opening a live session when storage is disabled", () => {
  vi.stubGlobal("sessionStorage", null);
  try {
    expect(activeBrowser("alice:one", "browser-c")).toBeNull();
  } finally {
    vi.unstubAllGlobals();
  }
});
