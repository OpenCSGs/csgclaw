import { messages } from "@/shared/i18n/messages";
import { LOCALE_STORAGE_KEY } from "@/shared/storage/keys";
import type { LocaleCode, TranslateFn } from "@/models/conversations";

type ErrorTranslationKey = keyof typeof messages.zh.errors;

export function detectInitialLocale(): LocaleCode {
  try {
    const stored = window.localStorage.getItem(LOCALE_STORAGE_KEY);
    if (stored === "zh" || stored === "en") {
      return stored;
    }
  } catch {
    // Browser language remains available when local storage is restricted.
  }
  return typeof navigator !== "undefined" && navigator.language.toLowerCase().startsWith("zh") ? "zh" : "en";
}

export function createTranslator(locale: LocaleCode): TranslateFn {
  return (key, params = {}) => {
    const value = resolveTranslation(locale, key);
    if (typeof value !== "string") {
      return key;
    }
    return value.replace(/\{(\w+)\}/g, (_, name) => `${params[name] ?? ""}`);
  };
}

export function resolveTranslation(locale: LocaleCode, key: string): unknown {
  const catalog = locale === "zh" ? messages.zh : messages.en;
  return key.split(".").reduce<unknown>((current, part) => {
    if (!current || typeof current !== "object") {
      return undefined;
    }
    return (current as Record<string, unknown>)[part];
  }, catalog);
}

export function localizeRole(role: string, t: TranslateFn): string {
  return t(`roles.${role}`) === `roles.${role}` ? role : t(`roles.${role}`);
}

// Legacy contract: function localizeTemplateSourceTag(source, locale)
export function localizeTemplateSourceTag(source: unknown, locale: LocaleCode): string {
  const value = String(source ?? "").trim();
  if (!value) {
    return "-";
  }
  if (locale === "zh") {
    if (value === "builtin") {
      return "内建";
    }
    if (value === "local") {
      return "本地";
    }
    if (value === "official") {
      return "官方";
    }
    if (value === "personal") {
      return "个人";
    }
  }
  return value;
}

export function localizeError(raw: unknown, t: TranslateFn): string {
  const cleaned = String(raw ?? "").trim();
  if (!cleaned) {
    return "";
  }
  const errorKeys = Object.keys(messages.zh.errors) as ErrorTranslationKey[];
  for (const key of errorKeys) {
    if (cleaned.includes(key)) {
      return t(`errors.${key}`);
    }
    const englishValue = messages.en.errors[key];
    if (englishValue && cleaned.includes(englishValue)) {
      return t(`errors.${key}`);
    }
    const prefix = `${key}:`;
    if (cleaned.startsWith(prefix)) {
      const suffix = cleaned.slice(prefix.length).trim();
      return `${t(`errors.${key}`)} ${suffix}`;
    }
  }
  return cleaned;
}

export function localizeAPIError(error: unknown, t: TranslateFn, fallback = ""): string {
  const defaultFallback = localizeErrorFallback(fallback, t) || defaultAPIError(t);
  if (error && typeof error === "object" && "code" in error) {
    const code = String((error as { code?: unknown }).code || "").trim();
    if (code) {
      if ("filePath" in error && typeof error.filePath === "string" && error.filePath && code.startsWith("drive_")) {
        const detailKey = `errors.${code}_detail`;
        const detail = t(detailKey, { path: error.filePath });
        if (detail !== detailKey) return detail;
      }
      if (
        code === "skill_already_exists" &&
        "skillName" in error &&
        typeof error.skillName === "string" &&
        error.skillName
      ) {
        return t("errors.skill_already_exists_detail", { name: error.skillName });
      }
      if (code === "template_publish_file_too_large") {
        const { filePath, maxFileBytes } = error as { filePath?: unknown; maxFileBytes?: unknown };
        if (typeof filePath === "string" && filePath && typeof maxFileBytes === "number" && maxFileBytes > 0) {
          return t("errors.template_publish_file_too_large_detail", {
            path: filePath,
            limit: maxFileBytes / (1024 * 1024),
          });
        }
      }
      const key = `errors.${code}`;
      const localized = t(key);
      const codeFallback = localized !== key ? localized : defaultFallback;
      if (code === "dsh_path_conflict" && "message" in error) {
        const detail = String((error as { message?: unknown }).message ?? "")
          .trim()
          .replace(/^dsh_path_conflict:\s*/, "");
        if (detail) {
          const conflict = detail.match(
            /^PATH resolves a different DSH installation: agents would start "([^"]+)" \((.+?)\) instead of the newly installed launcher "([^"]+)" \((.+?)\); remove the other DSH from PATH or put "([^"]+)" first in PATH$/,
          );
          if (conflict) {
            const [, activePath, activeVersion, launcherPath, launcherVersion, binDir] = conflict;
            const structured = t("errors.dsh_path_conflict_paths", {
              activePath,
              activeVersion,
              launcherPath,
              launcherVersion,
              binDir,
            });
            if (structured !== "errors.dsh_path_conflict_paths") {
              return structured;
            }
          }
          const template = t("errors.dsh_path_conflict_detail", { detail });
          return template !== "errors.dsh_path_conflict_detail" ? template : detail;
        }
      }
      if (code === "template_publish_failed" && "message" in error) {
        const message = localizeUnknownError((error as { message?: unknown }).message, t, codeFallback);
        if (message) {
          return message;
        }
      }
      if (localized !== key) {
        return localized;
      }
    }
  }
  if (error && typeof error === "object" && "message" in error) {
    return localizeUnknownError((error as { message?: unknown }).message, t, defaultFallback);
  }
  return localizeUnknownError(error, t, defaultFallback);
}

function localizeErrorFallback(fallback: unknown, t: TranslateFn): string {
  const localized = localizeError(fallback, t);
  if (isChineseTranslator(t) && isLikelyEnglishDiagnostic(localized)) {
    return defaultAPIError(t);
  }
  return localized;
}

function localizeUnknownError(raw: unknown, t: TranslateFn, fallback: string): string {
  const localized = localizeError(raw, t);
  if (!localized) {
    return fallback;
  }
  if (isChineseTranslator(t) && isLikelyEnglishDiagnostic(localized)) {
    return fallback;
  }
  return localized;
}

function defaultAPIError(t: TranslateFn): string {
  const key = "errors.unknown_api_error";
  const localized = t(key);
  return localized === key ? "" : localized;
}

function isChineseTranslator(t: TranslateFn): boolean {
  return t("errors.unknown_api_error") === messages.zh.errors.unknown_api_error;
}

function isLikelyEnglishDiagnostic(value: string): boolean {
  return /[A-Za-z]/.test(value) && !/[\u4e00-\u9fff]/.test(value);
}

// Keep diagnostic context for operations whose failures require troubleshooting.
export function localizeAPIErrorWithDiagnostics(error: unknown, t: TranslateFn, fallback = ""): string {
  const summary = localizeAPIError(error, t, fallback);
  if (
    error &&
    typeof error === "object" &&
    "code" in error &&
    (error.code === "template_cloud_cleanup_pending" ||
      error.code === "template_cloud_publish_timeout" ||
      error.code === "template_publish_file_too_large" ||
      error.code === "template_publish_total_too_large")
  )
    return summary;
  if (!error || typeof error !== "object") return summary;
  const value = error as { code?: unknown; message?: unknown; status?: unknown };
  const message = typeof value.message === "string" ? value.message.trim() : "";
  const code = typeof value.code === "string" ? value.code.trim() : "";
  const status = typeof value.status === "number" ? `HTTP ${value.status}` : "";
  const context = [status, code].filter(Boolean).join(" · ");
  return [summary, context, message && message !== summary ? message : ""].filter(Boolean).join("\n");
}
