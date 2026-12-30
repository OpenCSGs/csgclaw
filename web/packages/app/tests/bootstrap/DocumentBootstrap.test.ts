import { readFileSync } from "node:fs";
import path from "node:path";

const indexHTML = readFileSync(path.resolve(process.cwd(), "index.html"), "utf8");

describe("document bootstrap", () => {
  it.each([
    [null, false, "dark"],
    [null, true, "dark"],
    ["system", false, "dark"],
    ["invalid", false, "dark"],
    ["dark", false, "dark"],
    ["light", true, "light"],
    ["restricted", false, "dark"],
    [null, undefined, "dark"],
  ] as const)("sets the first paint for preference %s and system dark=%s on a cloud mount", (saved, dark, expected) => {
    const originalLocation = `${window.location.pathname}${window.location.search}${window.location.hash}`;
    const originalStoredTheme = localStorage.getItem("csgclaw.im.theme");
    const originalTheme = document.documentElement.dataset.theme;
    const originalColorScheme = document.documentElement.style.colorScheme;

    try {
      window.history.replaceState({}, "", "/v1/sandboxes/test-sandbox?jwt=redacted");
      vi.stubGlobal("matchMedia", dark === undefined ? undefined : () => ({ matches: dark }));
      if (saved === "restricted") {
        vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
          throw new Error("Restricted storage");
        });
      } else if (saved === null) {
        localStorage.removeItem("csgclaw.im.theme");
      } else {
        localStorage.setItem("csgclaw.im.theme", saved);
      }
      document.querySelectorAll("base").forEach((base) => base.remove());

      const parsedIndex = new DOMParser().parseFromString(indexHTML, "text/html");
      const bootstrap = parsedIndex.querySelector<HTMLScriptElement>("#document-bootstrap");
      const favicon = parsedIndex.querySelector<HTMLLinkElement>('link[rel="icon"]');

      expect(bootstrap).not.toBeNull();
      expect(parsedIndex.querySelector('script[src="document-bootstrap.js"]')).toBeNull();

      window.eval(bootstrap!.textContent ?? "");
      expect(document.baseURI).toBe(`${window.location.origin}/v1/sandboxes/test-sandbox/`);
      expect(new URL(favicon!.getAttribute("href")!, document.baseURI).pathname).toBe(
        "/v1/sandboxes/test-sandbox/favicon.ico",
      );
      const fonts = parsedIndex.querySelector<HTMLLinkElement>('link[rel="stylesheet"]');
      expect(new URL(fonts!.getAttribute("href")!, document.baseURI).pathname).toBe(
        "/v1/sandboxes/test-sandbox/fonts/faces.css",
      );
      expect(document.documentElement.dataset.theme).toBe(expected);
      expect(document.documentElement.style.colorScheme).toBe(expected);
    } finally {
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
      document.querySelectorAll("base").forEach((base) => base.remove());
      window.history.replaceState({}, "", originalLocation);
      if (originalStoredTheme === null) {
        localStorage.removeItem("csgclaw.im.theme");
      } else {
        localStorage.setItem("csgclaw.im.theme", originalStoredTheme);
      }
      if (originalTheme === undefined) {
        delete document.documentElement.dataset.theme;
      } else {
        document.documentElement.dataset.theme = originalTheme;
      }
      document.documentElement.style.colorScheme = originalColorScheme;
    }
  });
});
