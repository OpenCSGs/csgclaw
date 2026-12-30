import { readFileSync } from "node:fs";
import { parse } from "postcss";

// Compare the shared contract without requiring the standalone package to import the app.
function readTheme(file: string, prefix = "--", media = "") {
  const sheet = parse(readFileSync(file, "utf8").replaceAll(prefix, "--"));
  const roles: Record<string, Record<string, string>> = { light: {}, dark: {} };
  // Resolve base rules first, then apply only the requested device preference.
  sheet.walkAtRules("media", (rule) => {
    if (rule.params === media && rule.nodes) rule.replaceWith(...rule.nodes);
    else rule.remove();
  });
  sheet.walkRules((rule) => {
    if (!rule.selector.includes(":root") || rule.selector.includes(":has(")) return;
    const modes = rule.selector.includes('data-theme="dark"') ? ["dark"] : ["light", "dark"];
    rule.walkDecls(/^--/, (declaration) => {
      for (const mode of modes) roles[mode][declaration.prop.slice(2)] = declaration.value.replace(/\s+/g, " ").trim();
    });
  });
  return roles;
}

const app = readTheme("src/shared/styles/tokens.css");
const ui = readTheme("../csgclaw-ui/src/theme.css", "--csgclaw-ui-");

test.each(["light", "dark"] as const)("shared %s roles agree with the app and resolve inside the package", (mode) => {
  const tokens = ui[mode];
  const { palettes } = JSON.parse(readFileSync("src/bootstrap/UiLab/figmaColors.json", "utf8"));
  for (const shade of [25, 50, 100, 200, 300, 400, 500, 600, 700, 800, 900, 950]) {
    expect(tokens[`brand-${shade}`]).toBe(palettes[`颜色/品牌/${shade}`]);
  }
  expect(tokens.bg).toBe(mode === "light" ? "#f7f8f7" : "#0e1011");
  expect(tokens.accent).toBe(mode === "light" ? "var(--brand-600)" : "var(--brand-200)");
  expect(tokens["on-danger"]).toBe("#ffffff");
  expect(["sm", "md", "lg", "xl", "2xl"].map((size) => tokens[`button-height-${size}`])).toEqual([
    "28px",
    "32px",
    "36px",
    "38px",
    "42px",
  ]);
  for (const size of ["sm", "md"]) {
    expect(tokens[`input-height-${size}`]).toBe(tokens[`button-height-${size}`]);
  }
  for (const [name, value] of Object.entries(tokens)) {
    expect(value, name).toBe(app[mode][name]);
    for (const [, reference] of value.matchAll(/var\(--([\w-]+)/g)) {
      expect(tokens[reference], name).toBeDefined();
    }
  }
});

test.each(["light", "dark"] as const)("own message highlights have a dedicated %s text role", (mode) => {
  const foreground = mode === "light" ? "var(--brand-700)" : "var(--brand-200)";
  expect(app[mode]["message-own-token-text"]).toBe(foreground);
});

test("touch controls share the same minimum heights in the app and library", () => {
  const appTouch = readTheme("src/shared/styles/tokens.css", "--", "(pointer: coarse)");
  const uiTouch = readTheme("../csgclaw-ui/src/theme.css", "--csgclaw-ui-", "(pointer: coarse)");
  for (const mode of ["light", "dark"] as const) {
    for (const name of [
      "input-height-sm",
      "input-height-md",
      ...["sm", "md", "lg", "xl", "2xl"].map((size) => `button-height-${size}`),
    ]) {
      expect(uiTouch[mode][name], name).toBe("44px");
      expect(appTouch[mode][name], name).toBe(uiTouch[mode][name]);
    }
  }
});

test("higher contrast keeps a single visible focus indicator in both themes", () => {
  const appContrast = readTheme("src/shared/styles/tokens.css", "--", "(prefers-contrast: more)");
  const uiContrast = readTheme("../csgclaw-ui/src/theme.css", "--csgclaw-ui-", "(prefers-contrast: more)");
  for (const mode of ["light", "dark"]) {
    for (const roles of [appContrast[mode], uiContrast[mode]]) {
      expect(roles["input-border"]).toBe("var(--muted)");
      expect(roles["focus-border"]).toBe("var(--text-1)");
      expect(roles["input-shadow-focus"]).toBe("var(--focus-ring)");
      expect(roles["focus-ring"]).toBe("0 0 0 2px var(--focus-border)");
    }
  }
});
