import { describe, expect, it } from "vitest";
import {
  defaultModelIDForProvider,
  insufficientModelContext,
  mergeModelProviderModelIDs,
  modelIDsForPicker,
  modelIDsForProviderSelection,
  modelPickerLabel,
  modelProviderMessageLabel,
  modelProviderStatusLabel,
  type ModelProvider,
} from "./modelProviders";
import { createTranslator } from "@/shared/i18n";

describe("mergeModelProviderModelIDs", () => {
  it("includes video-only models and keeps generative models after chat models", () => {
    expect(
      mergeModelProviderModelIDs(
        ["chat-model", "shared-model"],
        ["image-model", "shared-model"],
        ["video-model", "shared-model"],
      ),
    ).toEqual(["chat-model", "shared-model", "image-model", "video-model"]);
  });
});

describe("chat model context requirements", () => {
  it.each([
    ["provider", 8192, true],
    ["provider", 99999, true],
    ["provider", 100000, false],
    ["provider", 128000, false],
    ["provider", 0, false],
    ["user", 8192, false],
    ["catalog", 8192, false],
    ["default", 8192, false],
  ] as const)("checks %s capacity %i", (context_source, context_window, blocked) => {
    const provider = { model_defaults: { chat: { context_window, context_source } } };
    expect(insufficientModelContext(provider, "chat")).toBe(blocked ? context_window : undefined);
  });

  it("skips small deployments and media while retaining undeclared models", () => {
    const provider = {
      model_defaults: { short: { context_window: 8192, context_source: "provider" } },
      model_metadata: { short: { context_window: 200000, context_source: "user" } },
      imageModels: ["image"],
      speechModels: ["speech"],
    };
    expect(defaultModelIDForProvider("custom", ["short", "image", "speech", "unknown"], provider)).toBe("unknown");
    expect(defaultModelIDForProvider("custom", ["short", "image"], provider)).toBe("");
  });
});

describe("OpenCSG auto model selection", () => {
  it("puts auto first and selects it by default without changing its model ID", () => {
    const models = modelIDsForProviderSelection("opencsg", ["qwen3", "auto", "deepseek"]);
    expect(models).toEqual(["auto", "qwen3", "deepseek"]);
    expect(defaultModelIDForProvider("opencsg", models)).toBe("auto");
    expect(modelPickerLabel(createTranslator("en"), "opencsg", models[0])).toBe("Auto · Balanced");
  });

  it("migrates the legacy Auto choice to Balanced and keeps three tiers", () => {
    const models = ["other", "auto:balanced", "auto:quality", "auto", "auto:economy"];
    expect(modelIDsForPicker({ id: "staging", openCSGGateway: true }, models)).toEqual([
      "auto:economy",
      "auto:balanced",
      "auto:quality",
      "other",
    ]);
    expect(defaultModelIDForProvider("staging", models, { openCSGGateway: true })).toBe("auto:balanced");
    expect(modelPickerLabel(createTranslator("zh"), "staging", "auto:economy", true)).toBe("Auto · 经济");
    expect(modelIDsForPicker({ id: "custom" }, models)).toEqual(models);
    expect(modelPickerLabel(createTranslator("zh"), "staging", "auto", true)).toBe("Auto · 均衡");
    expect(modelPickerLabel(createTranslator("en"), "custom", "auto")).toBe("auto");
  });

  it("keeps other providers in their original order", () => {
    const models = ["qwen3", "auto", "deepseek"];
    expect(modelIDsForProviderSelection("custom", models)).toEqual(models);
    expect(defaultModelIDForProvider("custom", models)).toBe("qwen3");
  });
});

describe("model provider labels", () => {
  const zh = createTranslator("zh");
  const provider = { builtin: false, id: "default" } as ModelProvider;

  it("localizes provider statuses", () => {
    expect(modelProviderStatusLabel("connected", provider, zh)).toBe("已连接");
    expect(modelProviderStatusLabel("failed", provider, zh)).toBe("连接失败");
    expect(modelProviderStatusLabel("unknown", provider, zh)).toBe("尚未检查");
  });

  it("localizes known provider messages", () => {
    expect(modelProviderMessageLabel({ message: "connected", status: "connected" }, zh, "zh")).toBe("已连接");
    expect(modelProviderMessageLabel({ message: "base URL is required", status: "failed" }, zh, "zh")).toBe(
      "接口地址不能为空。",
    );
    expect(
      modelProviderMessageLabel(
        {
          message: "Claude Code auth was not found in macOS Keychain. Run csgclaw model auth login claude-code.",
          status: "failed",
        },
        zh,
        "zh",
      ),
    ).toBe("Claude Code 尚未登录。请运行 csgclaw model auth login claude-code。");
  });

  it("hides unknown English diagnostics only in Chinese", () => {
    const failed = { message: "HTTP 401 Unauthorized (/v1/models)", status: "failed" };
    expect(modelProviderMessageLabel(failed, zh, "zh")).toBe("检查失败，请核对连接信息后重试。");
    expect(modelProviderMessageLabel(failed, createTranslator("en"), "en")).toBe(failed.message);
  });
});
