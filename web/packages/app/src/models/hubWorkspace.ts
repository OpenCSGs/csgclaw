import { canPublishCommunityTemplateRuntime, normalizeRuntimeKind, type AgentTemplateLike } from "@/models/agents";
import type { LocaleCode, TranslateFn } from "@/models/conversations";
import type { WorkspaceEntry, WorkspaceFile, WorkspaceListing } from "@/models/workspace";

export type HubWorkspaceEntry = WorkspaceEntry;
export type HubWorkspaceFile = WorkspaceFile;
export type HubWorkspaceListing = WorkspaceListing;

export const HUB_REGISTRY_KIND_LOCAL = "local";
export const HUB_REGISTRY_KIND_REMOTE = "remote";
export const OFFICIAL_HUB_REGISTRY_NAME = "official";

export type HubTemplateSource = {
  name?: string | null;
  kind?: string | null;
};

export function isDeletableHubTemplate(template: HubTemplate | null | undefined): boolean {
  return (
    String(template?.source?.kind ?? "")
      .trim()
      .toLowerCase() === HUB_REGISTRY_KIND_LOCAL
  );
}

export function canPublishHubTemplateToCommunity(template: HubTemplate | null | undefined): boolean {
  if (!isDeletableHubTemplate(template)) {
    return false;
  }
  if (
    String(template?.template_type ?? "")
      .trim()
      .toLowerCase() === "team"
  )
    return true;
  return canPublishCommunityTemplateRuntime(template?.runtime_kind || template?.workspace?.kind);
}

export function isHubTemplateMemoryEnabled(template: HubTemplate | null | undefined): boolean {
  const runtimeKind = String(template?.runtime_kind ?? "")
    .trim()
    .toLowerCase();
  if (runtimeKind !== "codex" && runtimeKind !== "dsh") return false;
  return (
    String(template?.runtime_options?.memory_mode ?? "enabled")
      .trim()
      .toLowerCase() !== "disabled"
  );
}

export function isVisibleInHubTemplateList(template: HubTemplate | null | undefined): boolean {
  if (
    String(template?.template_type ?? "")
      .trim()
      .toLowerCase() === "team"
  )
    return true;
  const sourceKind = String(template?.source?.kind ?? "")
    .trim()
    .toLowerCase();
  if (sourceKind === HUB_REGISTRY_KIND_REMOTE) {
    return true;
  }
  return (
    String(template?.role ?? "")
      .trim()
      .toLowerCase() === "worker"
  );
}

export const HubTemplateErrorCodes = {
  accountEmailMissing: "USER-ERR-18",
  communityNameConflict: "SYS-ERR-4",
  deployResourceUnavailable: "RESOURCE-ERR-1",
  reviewFailed: "AGENT-ERR-23",
  reviewPending: "AGENT-ERR-22",
  sensitiveCheckPending: "AGENT-ERR-25",
  sensitiveInformation: "SENSITIVE-ERR-0",
  templateAlreadyExists: "template_already_exists",
} as const;

export function hubTemplateErrorCode(error: unknown): string {
  if (!error || typeof error !== "object" || !("code" in error)) {
    return "";
  }
  return String((error as { code?: unknown }).code ?? "").trim();
}

export type HubTemplate = AgentTemplateLike & {
  template_type?: "agent" | "team" | string;
  team?: {
    title: string;
    description?: string;
    collaboration_guide?: string;
    lead_member_id: string;
    members: Array<{
      id: string;
      name: string;
      role?: string;
      path: string;
      agent?: {
        avatar?: string;
        description?: string;
        runtime_kind?: string;
        image?: string;
        image_env?: Array<{ name: string; required?: boolean; secret?: boolean; default?: string }>;
        runtime_options?: Record<string, unknown>;
        model_config?: {
          model_id?: string;
          auto_profile?: string;
          reasoning_effort?: string;
        } | null;
      } | null;
    }>;
  } | null;
  tags?: string[] | null;
  recommended?: boolean;
  uid?: string;
  source_agent_id?: string;
  publications?: Array<{
    site: string;
    namespace: string;
    template_id: string;
    revision: number;
    published_at: string;
  }>;
  revision?: number;
  latest_revision?: number;
  version_count?: number;
  version?: string;
  namespace?: string;
  metadata?: HubTemplateMetadata | null;
  source?: HubTemplateSource | null;
  updated_at?: string | null;
  workspace?: {
    entries?: HubWorkspaceEntry[];
    kind?: string | null;
  } | null;
};

export function hasTeamMemberProfiles(template: HubTemplate): boolean {
  const members = template.team?.members;
  return Boolean(members?.length && members.every((member) => member.agent));
}

export function hasCompleteHubTemplateDetail(template: HubTemplate | null | undefined): boolean {
  if (!template?.id || typeof template.revision !== "number" || template.revision < 1) return false;
  return template.template_type !== "team" || hasTeamMemberProfiles(template);
}

export type HubTemplateMetadata = {
  sensitive_check?: {
    status?: string | null;
    failure_details?: Array<{
      path?: string | null;
      status?: string | null;
      message?: string | null;
    }> | null;
  } | null;
};

export type HubTemplateReviewState = {
  kind: "pending" | "exception";
  paths: string[];
};

export function upsertHubTemplateReviewState(
  templates: readonly HubTemplate[] | undefined,
  templateID: string,
  status: "Pending" | "Fail",
  message = "",
  runtimeKind: unknown = "",
): HubTemplate[] {
  const id = templateID.trim();
  if (!id) return [...(templates ?? [])];
  const separator = id.indexOf("/");
  const namespace = separator > 0 ? id.slice(0, separator) : "";
  const name = separator >= 0 ? id.slice(separator + 1) : id;
  const sensitiveCheck = {
    status,
    failure_details: message.trim() ? [{ message: message.trim() }] : [],
  };
  const normalizedRuntimeKind = normalizeRuntimeKind(runtimeKind);
  const current = templates ?? [];
  const existingIndex = current.findIndex((template) => template.id === id);
  if (existingIndex < 0) {
    return [
      ...current,
      {
        id,
        name,
        namespace: namespace || undefined,
        role: "worker",
        runtime_kind: normalizedRuntimeKind || undefined,
        source: { kind: HUB_REGISTRY_KIND_REMOTE, name: OFFICIAL_HUB_REGISTRY_NAME },
        metadata: { sensitive_check: sensitiveCheck },
      },
    ];
  }
  return current.map((template, index) =>
    index === existingIndex
      ? {
          ...template,
          runtime_kind: template.runtime_kind || normalizedRuntimeKind || undefined,
          metadata: {
            ...template.metadata,
            sensitive_check: (template.metadata?.sensitive_check?.failure_details ?? []).some((detail) =>
              Boolean(String(detail?.path ?? "").trim()),
            )
              ? template.metadata?.sensitive_check
              : sensitiveCheck,
          },
        }
      : template,
  );
}

export function hubTemplateReviewState(template: HubTemplate | null | undefined): HubTemplateReviewState | null {
  const check = template?.metadata?.sensitive_check;
  const status = String(check?.status ?? "")
    .trim()
    .toLowerCase();
  if (status !== "pending" && status !== "exception" && status !== "fail") {
    return null;
  }
  const paths = (check?.failure_details ?? []).map((detail) => String(detail?.path ?? "").trim()).filter(Boolean);
  return { kind: status === "pending" ? "pending" : "exception", paths };
}

export function mergeHubTemplateDetail(
  detail: HubTemplate | null | undefined,
  summary: HubTemplate | null | undefined,
): HubTemplate | null {
  if (!detail) return summary ?? null;
  if (!summary || detail.id !== summary.id || detail.metadata?.sensitive_check) return detail;
  return summary.metadata?.sensitive_check ? { ...detail, metadata: summary.metadata } : detail;
}

export function hubTemplateFullName(template: HubTemplate | null | undefined): string {
  const displayName = String(template?.display_name ?? "").trim();
  const name = displayName || String(template?.name ?? "").trim();
  const namespace = String(template?.namespace ?? "").trim();
  if (namespace && name) {
    return `${namespace}/${name}`;
  }
  return name || String(template?.id ?? "").trim();
}

const HUB_TIME_ZONE = "Asia/Shanghai";

export function formatHubDate(value: string | number | Date | null | undefined, locale: LocaleCode): string {
  if (!value) {
    return "-";
  }
  return new Intl.DateTimeFormat(locale === "zh" ? "zh-CN" : "en-US", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    timeZone: HUB_TIME_ZONE,
  }).format(new Date(value));
}

export function formatHubDateTime(value: string | number | Date | null | undefined, locale: LocaleCode): string {
  if (!value) {
    return "-";
  }
  return `${new Intl.DateTimeFormat(locale === "zh" ? "zh-CN" : "en-US", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
    timeZone: HUB_TIME_ZONE,
  }).format(new Date(value))} (UTC+8)`;
}

export function formatHubTemplateCount(count: number, locale: LocaleCode, t: TranslateFn): string {
  if (locale === "zh") {
    return `共 ${count} ${t("resourcesTemplateCountSuffix")}`;
  }
  return `${count} ${t("resourcesTemplateCountSuffix")}`;
}
