import assert from "node:assert/strict";
import test from "node:test";
import {
  desktopMessages,
  resolveDesktopLocale,
  translateDesktopMessage,
} from "./desktopMessages";

test("resolveDesktopLocale prefers the in-app selection over the system locale", () => {
  assert.equal(resolveDesktopLocale("zh", "en-US"), "zh");
  assert.equal(resolveDesktopLocale("en", "zh-CN"), "en");
});

test("resolveDesktopLocale detects Chinese system locales", () => {
  for (const systemLocale of ["zh", "zh-CN", "zh-Hans", "zh_TW", "ZH-hk"]) {
    assert.equal(resolveDesktopLocale(undefined, systemLocale), "zh");
  }
  for (const systemLocale of ["en", "en-US", "ja-JP", "fr-FR", "", "zhx", "zhHant"]) {
    assert.equal(resolveDesktopLocale(undefined, systemLocale), "en");
  }
});

test("both catalogs expose the same keys", () => {
  assert.deepEqual(
    Object.keys(desktopMessages("zh")).sort(),
    Object.keys(desktopMessages("en")).sort(),
  );
});

test("translateDesktopMessage interpolates known params and leaves unknown ones", () => {
  assert.equal(
    translateDesktopMessage("zh", "oauthMessage", { hostname: "gitlab.example.com" }),
    "CSGClaw 希望在浏览器中打开 gitlab.example.com。",
  );
  assert.equal(
    translateDesktopMessage("en", "oauthMessage", { hostname: "gitlab.example.com" }),
    "CSGClaw wants to open gitlab.example.com in your browser.",
  );
  assert.equal(
    translateDesktopMessage("en", "oauthMessage", {}),
    "CSGClaw wants to open {hostname} in your browser.",
  );
});

test("English quit dialog copy stays verbatim", () => {
  assert.equal(translateDesktopMessage("en", "quitTitle"), "Quit CSGClaw?");
  assert.equal(
    translateDesktopMessage("en", "quitMessage"),
    "Quitting stops the local CSGClaw service and any running agents.",
  );
  assert.equal(translateDesktopMessage("en", "quitConfirm"), "Quit CSGClaw");
  assert.equal(translateDesktopMessage("en", "quitCancel"), "Keep Running");
  assert.equal(translateDesktopMessage("en", "trayQuit"), "Quit");
  assert.equal(translateDesktopMessage("en", "recoveryOpenLogs"), "Open Logs");
});

test("Chinese quit dialog matches the shipped wording", () => {
  assert.equal(translateDesktopMessage("zh", "quitTitle"), "退出 CSGClaw？");
  assert.equal(
    translateDesktopMessage("zh", "quitMessage"),
    "退出后，本地 CSGClaw 服务和所有正在运行的智能体都会停止。",
  );
  assert.equal(translateDesktopMessage("zh", "quitCancel"), "继续运行");
});

test("every message is non-empty in both catalogs", () => {
  for (const locale of ["zh", "en"] as const) {
    for (const [key, value] of Object.entries(desktopMessages(locale))) {
      assert.ok(value.trim().length > 0, `${locale}.${key} must not be empty`);
    }
  }
});
