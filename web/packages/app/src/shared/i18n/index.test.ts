import { apiErrorFromText } from "@/api/client";
import { describe, expect, it } from "vitest";
import { createTranslator, localizeAPIError } from "@/shared/i18n";

const conflictMessage =
  'dsh_path_conflict: PATH resolves a different DSH installation: agents would start "C:\\old\\dsh.cmd" (0.1.7) instead of the newly installed launcher "C:\\new\\dsh.cmd" (0.3.0); remove the other DSH from PATH or put "C:\\new\\dsh.cmd" first in PATH';

describe("localizeAPIError", () => {
  it("names duplicate skill uploads in both locales", () => {
    const error = apiErrorFromText(
      409,
      JSON.stringify({ error: { code: "skill_already_exists", skill_name: "alpha" } }),
    );
    expect(localizeAPIError(error, createTranslator("zh"))).toBe("已存在名为“alpha”的技能，请勿重复导入。");
    expect(localizeAPIError(error, createTranslator("en"))).toBe(
      "A skill named “alpha” already exists. Do not import it again.",
    );
  });

  it("explains the skill archive size limit in both locales", () => {
    const error = apiErrorFromText(413, JSON.stringify({ error: { code: "skill_archive_too_large" } }));
    for (const locale of ["zh", "en"] as const) {
      expect(localizeAPIError(error, createTranslator(locale))).toContain("64 MiB");
    }
  });

  it("explains how to correct an invalid skill archive", () => {
    const error = apiErrorFromText(400, JSON.stringify({ error: { code: "skill_archive_invalid" } }));
    expect(localizeAPIError(error, createTranslator("zh"))).toMatch(/SKILL\.md.*YAML.*技能名称和描述/);
    expect(localizeAPIError(error, createTranslator("en"))).toMatch(/SKILL\.md.*name and description.*YAML/);
  });

  it("surfaces the conflict paths and versions returned by the backend for zh", () => {
    const text = localizeAPIError({ code: "dsh_path_conflict", message: conflictMessage }, createTranslator("zh"));
    expect(text).toContain("C:\\old\\dsh.cmd");
    expect(text).toContain("C:\\new\\dsh.cmd");
    expect(text).toContain("0.1.7");
    expect(text).toContain("0.3.0");
    expect(text.startsWith("DSH 安装未生效")).toBe(true);
    expect(text).toContain("PATH 上有另一份 DSH 优先");
    expect(text).not.toContain("PATH resolves a different DSH installation");
  });

  it("surfaces the conflict paths and versions returned by the backend for en", () => {
    const text = localizeAPIError({ code: "dsh_path_conflict", message: conflictMessage }, createTranslator("en"));
    expect(text).toContain("C:\\old\\dsh.cmd");
    expect(text).toContain("C:\\new\\dsh.cmd");
    expect(text.startsWith("DSH installation did not take effect")).toBe(true);
    expect(text).toContain("agents would start C:\\old\\dsh.cmd (0.1.7)");
  });

  it("keeps the detail when the backend message has an unknown shape", () => {
    const text = localizeAPIError(
      {
        code: "dsh_path_conflict",
        message: "dsh_path_conflict: PATH resolves a different DSH installation: unexpected layout",
      },
      createTranslator("zh"),
    );
    expect(text).toBe("DSH 安装未生效：PATH resolves a different DSH installation: unexpected layout");
  });

  it("falls back to the generic zh message when the backend message is missing", () => {
    const text = localizeAPIError({ code: "dsh_path_conflict" }, createTranslator("zh"));
    expect(text).toBe("安装完成但 PATH 中仍有旧版 DSH 优先生效，请移除旧版或调整 PATH 顺序后重试。");
  });

  it("falls back to the generic en message when the backend message is missing", () => {
    const text = localizeAPIError({ code: "dsh_path_conflict", message: "" }, createTranslator("en"));
    expect(text).toBe(
      "DSH was installed but an older version in PATH still takes precedence. Remove the old DSH or reorder PATH, then retry.",
    );
  });

  it("keeps the generic wording for other installation error codes", () => {
    const text = localizeAPIError({ code: "dsh_install_failed", message: "npm ERR! boom" }, createTranslator("zh"));
    expect(text).toBe("DeepSeek Harness 安装失败，请检查网络或 npm 配置后重试。");
  });
});
