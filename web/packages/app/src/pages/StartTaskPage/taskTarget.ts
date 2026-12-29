export type TaskTarget =
  | { kind: "agent" | "team" | "cloud"; id: string }
  | { kind: "solo" }
  | { kind: "squad"; members: string[]; leader?: string };

// Older squad drafts omitted the implicit Manager from their member list.
export function squadMembers(target: Extract<TaskTarget, { kind: "squad" }>, managerID?: string | null) {
  if (target.leader || !managerID || target.members.includes(managerID)) return target.members;
  return [managerID, ...target.members];
}

export function withoutRemoteMembers(
  target: Extract<TaskTarget, { kind: "squad" }>,
  managerID?: string | null,
): TaskTarget {
  const members = squadMembers(target, managerID).filter((id) => !id.startsWith("scion_remote:"));
  if (members.length >= 2) return { ...target, members };
  if (members[0] && members[0] !== managerID) return { kind: "agent", id: members[0] };
  return { kind: "solo" };
}

// The recipient is both the history selection and part of the composer's draft key.
// Keep drafts separate by membership, independent of the order of the clicks.
export function taskTargetKey(target: TaskTarget): string {
  if (target.kind === "solo") return "solo";
  if (target.kind === "squad") {
    const members = [...new Set(target.members)].sort();
    return `squad:${JSON.stringify(target.leader ? { members, leader: target.leader } : members)}`;
  }
  return `${target.kind}:${target.id}`;
}

export function parseTaskTarget(key: string): TaskTarget {
  if (key === "solo") return { kind: "solo" };
  if (key.startsWith("squad:")) {
    try {
      const saved: unknown = JSON.parse(key.slice("squad:".length));
      const ids = Array.isArray(saved)
        ? saved
        : saved && typeof saved === "object" && "members" in saved && saved.members;
      if (Array.isArray(ids) && ids.every((id) => typeof id === "string" && id)) {
        const members = [...new Set(ids)];
        if (Array.isArray(saved)) return { kind: "squad", members };
        if (
          saved &&
          typeof saved === "object" &&
          "leader" in saved &&
          typeof saved.leader === "string" &&
          members.includes(saved.leader) &&
          !saved.leader.startsWith("scion_remote:")
        ) {
          return { kind: "squad", members, leader: saved.leader };
        }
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
