import { useEffect, useState } from "react";
import { fetchAgentSkillHealth } from "@/api/agents";
import type { AgentSkillSummary } from "@/api/agents";

// The agents overview reads skill health in one batch request and indexes the
// failing skills by agent, so opening the list never fans out one
// skill-summaries request per row. The snapshot is shared by every row and
// invalidated by `useAgentController` after skill mutations, so a fixed skill
// drops its badge without a reload.
const TTL_MS = 60_000;
// A backend that does not serve the batch endpoint (older build) answers 404
// for every refresh. Back off briefly instead of retrying on every mount.
const FAILURE_BACKOFF_MS = 30_000;

const EMPTY_MAP = new Map<string, AgentSkillSummary[]>();

type Snapshot = {
  at: number;
  byAgent: Map<string, AgentSkillSummary[]>;
};

let snapshot: Snapshot | null = null;
let failureAt = 0;
let inflight: Promise<Snapshot> | null = null;
// A refresh requested while a load is in flight must not spawn a second
// request; the completed load marks itself dirty and runs exactly one more.
let dirty = false;
// Every load carries a generation; only the newest generation may publish, so
// an invalidate during an in-flight request can never resurrect stale data.
let generation = 0;
const listeners = new Set<() => void>();

function publish(next: Snapshot) {
  snapshot = next;
  failureAt = 0;
  listeners.forEach((listener) => listener());
}

function normalize(payload: Record<string, AgentSkillSummary[]> | null | undefined): Map<string, AgentSkillSummary[]> {
  const byAgent = new Map<string, AgentSkillSummary[]>();
  for (const [agentID, skills] of Object.entries(payload ?? {})) {
    const errors = (skills ?? []).filter((skill) => Boolean(skill.error));
    if (errors.length) byAgent.set(agentID, errors);
  }
  return byAgent;
}

function load(fresh = false): Promise<Snapshot> {
  if (inflight) {
    // Reuse the in-flight request instead of racing it. Only a mutation asks
    // for a follow-up: a row mounting while the first request is pending must
    // not multiply requests.
    if (fresh) dirty = true;
    return inflight;
  }
  const gen = ++generation;
  const request: Promise<Snapshot> = fetchAgentSkillHealth()
    .then((payload) => {
      const next = { at: Date.now(), byAgent: normalize(payload) };
      if (gen === generation) publish(next);
      return next;
    })
    .catch((error: unknown) => {
      if (gen === generation) failureAt = Date.now();
      throw error;
    })
    .finally(() => {
      if (inflight === request) inflight = null;
      if (dirty) {
        dirty = false;
        void load().catch(() => undefined);
      }
    });
  inflight = request;
  return request;
}

// invalidateAgentSkillHealth publishes an empty snapshot first, so subscribers
// re-render (and drop stale badges) synchronously, then refreshes in the
// background. It never throws into the caller: skill mutations in dialogs run
// it from a `finally` block.
export function invalidateAgentSkillHealth() {
  // Any response already in flight predates the mutation and must be dropped
  // even if it is the request the refresh reuses below.
  generation += 1;
  publish({ at: 0, byAgent: EMPTY_MAP });
  try {
    void load(true).catch(() => undefined);
  } catch {
    // A synchronous failure (e.g. a throwing fetch stub) must not escape.
  }
}

// Tests share the module-scoped snapshot; reset it explicitly instead of
// relying on a timed TTL or on warm-up calls.
export function resetAgentSkillHealthForTests() {
  snapshot = null;
  failureAt = 0;
  inflight = null;
  dirty = false;
  generation += 1;
}

export function useAgentSkillHealth(): Map<string, AgentSkillSummary[]> {
  const [health, setHealth] = useState(() => snapshot?.byAgent ?? EMPTY_MAP);
  useEffect(() => {
    let active = true;
    const sync = () => {
      if (active) setHealth(snapshot?.byAgent ?? EMPTY_MAP);
    };
    const ensureFresh = () => {
      if (snapshot && Date.now() - snapshot.at <= TTL_MS) {
        sync();
        return;
      }
      if (!inflight && failureAt && Date.now() - failureAt < FAILURE_BACKOFF_MS) return;
      void load().catch(() => undefined);
    };
    listeners.add(sync);
    ensureFresh();
    // The TTL is enforced while the page stays mounted, not only on mount.
    const timer = window.setInterval(ensureFresh, TTL_MS);
    return () => {
      active = false;
      listeners.delete(sync);
      window.clearInterval(timer);
    };
  }, []);
  return health;
}
