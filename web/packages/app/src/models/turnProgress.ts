import type { IMMessage, TranslateFn } from "@/models/conversations";

export type ProgressTool = {
  details_version?: number;
  name: string;
  summary?: string;
  target_path?: string;
  actions: string[];
  status: string;
  input?: string;
  output?: string;
  command?: string;
  cwd?: string;
  exit_code?: number;
  duration_ms?: number;
  truncated?: boolean;
};
export type ProgressItem = {
  id: string;
  kind: "commentary" | "reasoning" | "tool";
  text?: string;
  tool?: ProgressTool;
};
export type TurnProgress = {
  private_output?: boolean;
  final_text?: string;
  id: string;
  revision: number;
  status: string;
  started_at: string;
  updated_at: string;
  ended_at?: string;
  items: ProgressItem[];
  error?: string;
  runtime_exit?: { reason: string; status?: string; pid?: number; version?: string; at: string };
  model_request?: ModelRequestStatus;
  model_retries?: ModelRetry[];
  capabilities?: string[];
};
export type ModelRetry = {
  request_id?: string;
  category: string;
  source: string;
  code?: string;
  http_status?: number;
  attempt: number;
  max_attempts: number;
  wait_ms: number;
  outcome?: "recovered" | "failed" | "stopped";
  failure?: Pick<ModelRequestStatus, "category" | "source" | "code" | "http_status">;
};

export function latestModelRetries(retries: readonly ModelRetry[]): ModelRetry[] {
  const groups: ModelRetry[] = [];
  const byRequest = new Map<string, number>();
  for (const retry of retries) {
    // Older snapshots only identify a new group when the attempt number resets.
    const last = groups.at(-1);
    const index = retry.request_id
      ? byRequest.get(retry.request_id)
      : last && !last.request_id && retry.attempt > last.attempt
        ? groups.length - 1
        : undefined;
    if (index !== undefined) {
      groups[index] = retry;
    } else {
      if (retry.request_id) byRequest.set(retry.request_id, groups.length);
      groups.push(retry);
    }
  }
  return groups;
}
export type ModelRequestStatus = {
  state: "queued" | "retrying" | "failed" | "recovered" | "stopped";
  category: string;
  source: string;
  request_id: string;
  gateway_request_id?: string;
  code?: string;
  http_status?: number;
  details?: string;
  attempt?: number;
  max_attempts?: number;
  retry_at?: string;
  retry_after_seconds?: number;
  retry_wait_limit_seconds?: number;
  retry_budget_seconds?: number;
};
function record(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}
export function parseTurnProgress(message: unknown): TurnProgress | null {
  const metadata = record(record(message)?.metadata);
  const progress = record(record(metadata?.csgclaw)?.turn_progress);
  if (
    !progress ||
    typeof progress.id !== "string" ||
    typeof progress.revision !== "number" ||
    typeof progress.status !== "string" ||
    typeof progress.started_at !== "string" ||
    !Array.isArray(progress.items) ||
    (progress.capabilities !== undefined &&
      (!Array.isArray(progress.capabilities) ||
        !progress.capabilities.every((capability) => typeof capability === "string"))) ||
    !progress.items.every((item) => {
      const value = record(item);
      if (!value || typeof value.id !== "string" || !["commentary", "reasoning", "tool"].includes(String(value.kind)))
        return false;
      if (value.kind !== "tool") return value.text === undefined || typeof value.text === "string";
      const tool = record(value.tool);
      return (
        tool &&
        typeof tool.name === "string" &&
        typeof tool.status === "string" &&
        Array.isArray(tool.actions) &&
        tool.actions.every((action) => typeof action === "string")
      );
    })
  )
    return null;
  return progress as TurnProgress;
}
export function newerProgressMessage<T>(previous: T, incoming: T): T {
  const old = parseTurnProgress(previous);
  const next = parseTurnProgress(incoming);
  return old && next && old.id === next.id && old.revision >= next.revision ? previous : incoming;
}
export function progressActive(progress: TurnProgress): boolean {
  return progress.status === "running" || progress.status === "waiting";
}

// Mirrors the work-lease capability gate: a persisted snapshot that never
// advertised stop support must not render an actionable stop control.
export function progressStoppable(progress: TurnProgress): boolean {
  return progress.capabilities?.includes("turn_stop_v1") === true;
}

export function turnProgressFailed(progress: TurnProgress): boolean {
  return progress.status === "failed" || progress.status === "interrupted";
}
export function progressDuration(progress: TurnProgress, now: number): string {
  const start = Date.parse(progress.started_at);
  const end = Date.parse(progress.ended_at || "");
  const seconds = Math.max(0, Math.floor(((Number.isFinite(end) ? end : now) - start) / 1000)) || 0;
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`;
}

export function formatProgressToolDuration(milliseconds: number | null | undefined, t: TranslateFn): string {
  if (milliseconds == null || !Number.isFinite(milliseconds) || milliseconds < 0) return "";
  if (milliseconds === 0) return t("progressToolDurationUnderMillisecond");
  if (milliseconds < 1000) return t("progressToolDurationMilliseconds", { milliseconds });
  return t("progressToolDurationSeconds", { seconds: (milliseconds / 1000).toFixed(1) });
}
export type ProgressGroup = { id: string; items: ProgressItem[]; kind: ProgressItem["kind"]; firstToolNumber: number };
export function progressGroups(items: ProgressItem[]): ProgressGroup[] {
  const result: ProgressGroup[] = [];
  let toolCount = 0;
  for (const item of items) {
    const last = result[result.length - 1];
    if (item.kind !== "commentary" && last?.kind === item.kind) last.items.push(item);
    else result.push({ id: `${item.kind}:${item.id}`, kind: item.kind, items: [item], firstToolNumber: toolCount + 1 });
    if (item.kind === "tool") toolCount += 1;
  }
  return result;
}
export function isExecutionToolKind(kind?: string): boolean {
  return /^(bash|command|execute|exec|exec_command|command_execution|shell|terminal)$/.test(kind?.toLowerCase() || "");
}
export function progressToolAction(tool: ProgressTool): string {
  return tool.actions[0] || (tool.command || isExecutionToolKind(tool.name) ? "execute" : "tool");
}
export function batchQuerySummary(input: unknown, t?: TranslateFn): string {
  const fields = record(input);
  const queries = (record(fields?.arguments) ?? fields)?.queries;
  if (!Array.isArray(queries) || !queries.length || !queries.every((q) => typeof q === "string" && q.trim())) return "";
  const first = queries[0].replace(/\s+/g, " ").trim();
  const query = first.length > 140 ? first.slice(0, 139) + "…" : first;
  if (queries.length === 1) return query;
  return t ? t("progressBatchQueries", { query, count: queries.length }) : "";
}

export function toolRowSummary(tool: ProgressTool, t?: TranslateFn): string {
  const action = progressToolAction(tool);
  if (action === "execute") return "";

  if (typeof tool.target_path === "string" && tool.target_path) {
    const path = tool.target_path;
    const tail = path.match(/([/\\])[^/\\]+[/\\][^/\\]+$/)?.[0];
    return tail && tail.length < path.length ? `…${tail}` : path;
  }

  let target = tool.summary || "";
  if (!target && tool.input) {
    try {
      const raw = record(JSON.parse(tool.input));
      const batch = batchQuerySummary(raw, t);
      if (batch) return batch;
      for (const fields of [record(raw?.action), record(raw?.arguments), raw]) {
        const value = [fields?.query, fields?.q, fields?.url, fields?.path, fields?.file].find(
          (item) => typeof item === "string" && item.trim(),
        );
        if (typeof value === "string") {
          target = value;
          break;
        }
      }
    } catch {
      // Old snapshots may have truncated JSON. Their tool name is still available.
    }
  }
  const summary = (target || (action === "tool" ? tool.name : "")).replace(/\s+/g, " ").trim();
  const command = tool.command?.replace(/\s+/g, " ").trim();
  return command && summary.includes(command) ? "" : summary.slice(0, 240);
}
export function succeededProgressTool(status: string): boolean {
  return ["completed", "complete", "done", "success", "succeeded"].includes(status);
}

export function progressToolStatus(rawStatus: string, exitCode?: number | null): string {
  const status = rawStatus.trim().toLowerCase();
  if (succeededProgressTool(status) && exitCode) return "failed";
  return status;
}
export function failedProgressTool(status: string): boolean {
  return ["failed", "error", "declined", "blocked", "timeout", "interrupted"].includes(status);
}
export function terminalTool(status = ""): boolean {
  return (
    succeededProgressTool(status) ||
    ["failed", "error", "canceled", "cancelled", "declined", "blocked", "timeout", "interrupted"].includes(status)
  );
}

// The activity inspector reads the same turn projection as the transcript.
export function expandProgressMessage(message: IMMessage): IMMessage[] {
  const progress = parseTurnProgress(message);
  if (!progress) return [message];
  const entries: IMMessage[] = progress.items.flatMap((item, index) => {
    if (item.kind === "reasoning") return [];
    const id = `${message.id}:${index}:${item.id}`;
    const tool = item.tool;
    const activity = tool
      ? {
          type: "com.opencsg.csgclaw.agent.activity",
          version: 1,
          channel: "csgclaw",
          room_id: "",
          sender: message.sender_id || "",
          event_id: id,
          origin_server_ts: Date.parse(progress.started_at),
          content: {
            msgtype: "com.opencsg.csgclaw.agent.tool",
            body: tool.name,
            tool: {
              id,
              kind: progressToolAction(tool),
              title: tool.name,
              progress_summary: toolRowSummary(tool),
              target_path: tool.target_path,
              status: tool.status,
              command: tool.command,
              cwd: tool.cwd,
              input_summary: tool.input,
              output_summary: tool.output,
              duration_ms: tool.duration_ms,
              exit_code: tool.exit_code,
            },
          },
        }
      : null;
    return {
      ...message,
      id,
      content: item.text || tool?.name || "",
      attachments: [],
      metadata: {
        csgclaw: activity
          ? { agent_activity: activity, delivery_kind: "tool" }
          : { delivery_kind: "activity", progress_item_kind: item.kind },
      },
    };
  });
  if (
    message.content?.replace(/\u200b/g, "").trim() ||
    progress.final_text ||
    progress.error ||
    message.attachments?.length
  )
    entries.push({
      ...message,
      content: message.content?.replace(/\u200b/g, "").trim()
        ? message.content
        : progress.final_text || progress.error || "",
    });
  return entries;
}

export function emptyCompletedProgress(message: IMMessage | null | undefined): boolean {
  if (!message) return false;
  const progress = parseTurnProgress(message);
  return (
    progress?.status === "succeeded" &&
    progress.items.length === 0 &&
    !progress.final_text &&
    !message.content?.replace(/\u200b/g, "").trim() &&
    !message.attachments?.length
  );
}
