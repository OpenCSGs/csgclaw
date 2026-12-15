export type TaskTarget =
  | { kind: "agent" | "team" | "cloud"; id: string }
  | { kind: "solo" }
  | { kind: "squad"; members: string[] };

// The recipient is both the history selection and part of the composer's draft key.
// Keep drafts separate by membership, independent of the order of the clicks.
export function taskTargetKey(target: TaskTarget): string {
  if (target.kind === "solo") return "solo";
  if (target.kind === "squad") return `squad:${JSON.stringify([...new Set(target.members)].sort())}`;
  return `${target.kind}:${target.id}`;
}

export function parseTaskTarget(key: string): TaskTarget {
  if (key === "solo") return { kind: "solo" };
  if (key.startsWith("squad:")) {
    try {
      const ids: unknown = JSON.parse(key.slice("squad:".length));
      if (Array.isArray(ids) && ids.every((id) => typeof id === "string" && id)) {
        return { kind: "squad", members: [...new Set(ids)] };
      }
    } catch {
      // Keep an invalid history entry unselectable until the user picks a new group.
    }
    return { kind: "squad", members: [] };
  }
  return {
    kind: key.startsWith("cloud:") ? "cloud" : key.startsWith("team:") ? "team" : "agent",
    id: key.slice(key.indexOf(":") + 1),
  };
}
