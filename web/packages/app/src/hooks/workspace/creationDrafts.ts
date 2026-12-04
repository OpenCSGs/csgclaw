import type { AgentCreationResources } from "@/models/agentCreation";
import type { AgentDraft } from "@/models/agents";
import { CREATION_DRAFT_STORAGE_PREFIX } from "@/shared/storage/keys";

const agentTextFields = [
  "name",
  "description",
  "instructions",
  "avatar",
  "runtime_name",
  "runtime_kind",
  "provider",
  "model_provider_id",
  "model_id",
  "reasoning_effort",
  "notifier_delivery_mode",
  "notifier_poll_interval",
  "notifier_remote_subscription_id",
] as const;

const runtimeFields = ["local_workspace_dir", "permission_mode"] as const;

export const emptyAgentCreationResources: AgentCreationResources = {
  skills: [],
  connectors: [],
  apps: [],
  knowledgeBases: [],
};

export type TeamCreationDraft = {
  title: string;
  description: string;
  memberIDs: string[];
};

function record(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function strings(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
}

function textFields<Key extends string>(value: unknown, fields: readonly Key[]): Partial<Record<Key, string>> {
  const input = record(value);
  const result: Partial<Record<Key, string>> = {};
  for (const key of fields) {
    const field = input[key];
    if (typeof field === "string") result[key] = field;
  }
  return result;
}

function mediaModel(value: unknown) {
  if (value === null) return null;
  const { provider_id, model_id } = record(value);
  return typeof provider_id === "string" && typeof model_id === "string" ? { provider_id, model_id } : undefined;
}

// Allowlist editable fields so credentials embedded in profile or runtime data never enter storage.
function safeAgentFields(value: unknown) {
  const input = record(value);
  const remoteURL = input.notifier_remote_url;
  const options = record(input.runtime_options);
  const drive = textFields(options.drive_workspace, ["user_id", "bucket", "prefix"] as const);
  const { address, key_ref, workspace_name } = record(options.drive_workspace);
  const imageModel = mediaModel(input.image_generation);
  const videoModel = mediaModel(input.video_generation);
  return {
    ...textFields(input, agentTextFields),
    // Relay URLs can carry embedded credentials as well as the dedicated token fields.
    ...(typeof remoteURL === "string" && !/[@?#]/.test(remoteURL) ? { notifier_remote_url: remoteURL } : {}),
    ...(typeof input.enable_fast_mode === "boolean" ? { enable_fast_mode: input.enable_fast_mode } : {}),
    ...(imageModel !== undefined ? { image_generation: imageModel } : {}),
    ...(videoModel !== undefined ? { video_generation: videoModel } : {}),
    runtime_options: {
      ...textFields(options, runtimeFields),
      ...(options.drive_workspace === null || Object.keys(drive).length === 3
        ? {
            drive_workspace:
              options.drive_workspace === null
                ? null
                : {
                    ...drive,
                    ...(typeof workspace_name === "string"
                      ? { workspace_name }
                      : typeof key_ref === "string" && drive.bucket
                        ? { workspace_name: drive.bucket }
                        : {}),
                    ...(typeof address === "string" && !/[@?#]/.test(address) ? { address } : {}),
                  },
          }
        : {}),
    },
    envRows: Array.isArray(input.envRows)
      ? input.envRows.flatMap((row) => {
          const { key, required } = record(row);
          return typeof key === "string" && key.trim() ? [{ key, required: required === true, value: "" }] : [];
        })
      : [],
  };
}

type AgentCreationDraft = {
  fields: Partial<AgentDraft>;
  resources: AgentCreationResources;
};

export function agentCreationDraft(
  current: AgentDraft,
  initial: AgentDraft,
  resources: AgentCreationResources,
): AgentCreationDraft | null {
  const safe = safeAgentFields(current);
  const baseline = safeAgentFields(initial);
  const fields: Partial<AgentDraft> = {};
  const runtimeOptions: NonNullable<AgentDraft["runtime_options"]> = Object.fromEntries(
    runtimeFields.flatMap((key) =>
      (safe.runtime_options[key]?.trim() || "") === (baseline.runtime_options[key]?.trim() || "")
        ? []
        : [[key, safe.runtime_options[key] ?? ""]],
    ),
  );
  if (
    JSON.stringify(safe.runtime_options.drive_workspace) !== JSON.stringify(baseline.runtime_options.drive_workspace)
  ) {
    runtimeOptions.drive_workspace = safe.runtime_options.drive_workspace ?? null;
  }
  if (Object.keys(runtimeOptions).length) fields.runtime_options = runtimeOptions;
  for (const key of [
    ...agentTextFields,
    "enable_fast_mode",
    "image_generation",
    "video_generation",
    "envRows",
  ] as const) {
    if (key === "name" || key === "description" || key === "instructions") {
      if (!safe[key]?.trim() && !baseline[key]?.trim()) continue;
    }
    if (JSON.stringify(safe[key]) !== JSON.stringify(baseline[key])) {
      Object.assign(fields, { [key]: safe[key] });
    }
  }
  if (safe.notifier_remote_url !== undefined && safe.notifier_remote_url !== baseline.notifier_remote_url) {
    fields.notifier_remote_url = safe.notifier_remote_url;
  }
  return Object.keys(fields).length || Object.values(resources).some((items) => items.length)
    ? { fields, resources: readResources(resources) }
    : null;
}

export function parseAgentCreationDraft(raw: string | null): AgentCreationDraft {
  const { fields, resources } = record(parseDraft(raw));
  const { envRows, runtime_options, ...textAndFlags } = safeAgentFields(fields);
  const storedFields = record(fields);
  return {
    fields: {
      ...textAndFlags,
      ...(Array.isArray(storedFields.envRows) ? { envRows } : {}),
      ...(storedFields.runtime_options ? { runtime_options } : {}),
    },
    resources: readResources(resources),
  };
}

function readResources(value: unknown): AgentCreationResources {
  const { skills, connectors, apps, knowledgeBases } = record(value);
  return {
    skills: strings(skills),
    connectors: strings(connectors),
    apps: strings(apps),
    knowledgeBases: Array.isArray(knowledgeBases)
      ? knowledgeBases.flatMap((item) => {
          const { id, name, configuredMCPName } = record(item);
          return typeof id === "string" && typeof name === "string"
            ? [{ id, name, ...(typeof configuredMCPName === "string" ? { configuredMCPName } : {}) }]
            : [];
        })
      : [],
  };
}

export function applyAgentCreationDraft(initial: AgentDraft, fields: Partial<AgentDraft>): AgentDraft {
  return {
    ...initial,
    ...fields,
    ...(fields.runtime_options ? { runtime_options: { ...initial.runtime_options, ...fields.runtime_options } } : {}),
    ...(fields.envRows
      ? { envRows: fields.envRows.map((row) => initial.envRows.find((entry) => entry.key === row.key) ?? row) }
      : {}),
  };
}

export function teamCreationDraft(
  title: string,
  description: string,
  memberIDs: string[],
  defaultMemberID: string,
): TeamCreationDraft | null {
  return title.trim() || description.trim() || memberIDs.some((id) => id !== defaultMemberID)
    ? { title, description, memberIDs }
    : null;
}

export function parseTeamCreationDraft(raw: string | null): TeamCreationDraft | null {
  const { title, description, memberIDs } = record(parseDraft(raw));
  return typeof title === "string" && typeof description === "string" && Array.isArray(memberIDs)
    ? { title, description, memberIDs: strings(memberIDs) }
    : null;
}

export function creationDraftKey(
  userID: string | undefined,
  kind: "agent" | "notification" | "team",
  templateID = "",
): string {
  return userID ? CREATION_DRAFT_STORAGE_PREFIX + JSON.stringify([userID, kind, templateID]) : "";
}

function parseDraft(raw: string | null): unknown {
  if (!raw) return null;
  try {
    return JSON.parse(raw);
  } catch {
    return null;
  }
}

export function readCreationDraft(key: string): string | null {
  if (!key) return null;
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

type CreationDraft = AgentCreationDraft | TeamCreationDraft;

export type CreationDraftSession = {
  key: string;
  stored: string | null;
  savedContent: CreationDraft | null;
};

export type CreationDraftSaveResult = true | "creationDraftSaveFailed" | "creationDraftConflict";

function serializeCreationDraft(draft: CreationDraft | null): string | null {
  return draft ? JSON.stringify(draft) : null;
}

export function saveCreationDraft(session: CreationDraftSession, draft: CreationDraft | null): CreationDraftSaveResult {
  const serialized = serializeCreationDraft(draft);
  if (serialized === serializeCreationDraft(session.savedContent)) return true;
  if (!session.key) return "creationDraftSaveFailed";
  try {
    const current = window.localStorage.getItem(session.key);
    if (current !== serialized && current !== session.stored) return "creationDraftConflict";
    if (current !== serialized) {
      if (serialized === null) window.localStorage.removeItem(session.key);
      else window.localStorage.setItem(session.key, serialized);
    }
    session.stored = serialized;
    session.savedContent = draft;
    return true;
  } catch {
    return "creationDraftSaveFailed";
  }
}

export function discardCreationDraft(session: CreationDraftSession): boolean {
  if (session.stored === null) return true;
  try {
    // Remove only the saved draft that this form opened or wrote.
    if (window.localStorage.getItem(session.key) === session.stored) {
      window.localStorage.removeItem(session.key);
    }
    session.stored = null;
    session.savedContent = null;
    return true;
  } catch {
    return false;
  }
}
