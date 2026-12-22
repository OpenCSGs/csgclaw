import type { ScionGraphEdge, ScionIssue } from "@/api/scionRooms";
import { parseTurnProgress } from "./turnProgress";
import type { IMMessage } from "./conversations";
import { issueDependencies, lane } from "./scionIssues";

export function roomProgress(nodes: ScionIssue[], edges: ScionGraphEdge[] | undefined, repo: string) {
  const { blockers } = issueDependencies(nodes, edges, repo);
  const byNumber = new Map(nodes.map((i) => [i.number, i]));
  const related = new Set(nodes.filter((i) => i.linked_to_room).map((i) => i.number));
  // Include direct dependencies of linked issues only, never the whole repository.
  const included = new Set(related);
  for (const [to, from] of blockers)
    for (const n of from) {
      if (related.has(n)) included.add(to);
      if (related.has(to)) included.add(n);
    }
  return nodes
    .filter((i) => included.has(i.number) && i.kind !== "epic")
    .map((issue) => {
      const pending = [...(blockers.get(issue.number) ?? [])].filter((n) => {
        const source = byNumber.get(n) ?? issue.relations?.find((r) => r.kind === "blocked_by" && r.number === n);
        return source?.state !== "closed" || source.close_reason !== "completed";
      });
      const state = pending.length ? "Blocked" : lane(issue);
      const commit = issue.workspace_commit;
      const revision =
        (state === "Review" || state === "Done") &&
        !issue.claim &&
        issue.close_reason !== "not_planned" &&
        commit &&
        /^[a-f0-9]{40,128}$/.test(commit)
          ? commit
          : "";
      return { issue, state, pending, revision, linked: related.has(issue.number) };
    })
    .sort((a, b) => a.issue.number - b.issue.number);
}

export function scionFailure(messages: IMMessage[]) {
  const seen = new Set<string>();
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    if (!m.sender_id || m.event || seen.has(m.sender_id)) continue;
    const meta = m.metadata?.csgclaw as { runtime_error?: boolean; error_code?: string; phase?: string } | undefined;
    const request = parseTurnProgress(m)?.model_request;
    if (request && request.state !== "failed") {
      seen.add(m.sender_id);
      continue;
    }
    if (!meta?.runtime_error && !request) {
      if (m.content.trim() && !meta?.phase?.includes("progress")) seen.add(m.sender_id);
      continue;
    }
    const code = request?.code || meta?.error_code || "";
    const key =
      request?.category === "rate_limit" ||
      request?.http_status === 429 ||
      ["rate_limit_exceeded", "user_rate_limit_exceeded", "user_g_rate_limit_exceeded"].includes(code)
        ? "scionRatePause"
        : ["authentication_error", "forbidden", "agent_access_denied"].includes(code)
          ? "scionAccessPause"
          : "scionStepFailed";
    return { sender: m.sender_id, id: m.id, key } as const;
  }
}

// Repair escaped line separators only in generated Scion link lists.
export function scionSummaryText(text: string) {
  if (!text.includes("https://scion.opencsg.com/") || !text.includes("\\n")) return text;
  return text
    .split(/(```[\s\S]*?```|`[^`\n]*`)/g)
    .map((part, i) =>
      i % 2
        ? part
        : part.replace(/(https:\/\/scion\.opencsg\.com\/[^\s\\]+?)(?:\\n)+/g, "$1\n").replace(/\\n(?=\s*[-*] )/g, "\n"),
    )
    .join("");
}
