import { describe, expect, it } from "vitest";
import { parseTaskTarget, taskTargetKey, withoutRemoteMembers } from "@/pages/StartTaskPage/taskTarget";

describe("start task target keys", () => {
  it("distinguishes squads by membership and round-trips IDs with separators", () => {
    const key = taskTargetKey({ kind: "squad", members: ["b", "a:1,2", "b"] });
    expect(key).toBe(taskTargetKey({ kind: "squad", members: ["a:1,2", "b"] }));
    expect(key).not.toBe(taskTargetKey({ kind: "squad", members: ["a:1", "2", "b"] }));
    expect(parseTaskTarget(key)).toEqual({ kind: "squad", members: ["a:1,2", "b"] });
  });
  it("keeps a separate draft for each leader and rejects a missing or remote leader", () => {
    const members = ["dev", "qa", "scion_remote:bot"];
    const key = taskTargetKey({ kind: "squad", members, leader: "dev" });
    expect(parseTaskTarget(key)).toEqual({ kind: "squad", members, leader: "dev" });
    expect(key).not.toBe(taskTargetKey({ kind: "squad", members, leader: "qa" }));
    for (const leader of ["missing", "scion_remote:bot"]) {
      expect(parseTaskTarget(taskTargetKey({ kind: "squad", members, leader }))).toEqual({
        kind: "squad",
        members: [],
      });
    }
  });
  it("preserves the remaining local recipient when a repository changes", () => {
    const remote = "scion_remote:bot";
    expect(withoutRemoteMembers({ kind: "squad", members: ["dev", remote], leader: "dev" }, "manager")).toEqual({
      kind: "agent",
      id: "dev",
    });
    expect(withoutRemoteMembers({ kind: "squad", members: [remote] }, "manager")).toEqual({ kind: "solo" });
    expect(withoutRemoteMembers({ kind: "squad", members: ["dev", "qa", remote], leader: "qa" }, "manager")).toEqual({
      kind: "squad",
      members: ["dev", "qa"],
      leader: "qa",
    });
  });
  it("keeps existing targets and rejects malformed squad selections", () => {
    for (const key of ["solo", "team:id", "agent:id", "cloud:abc:def"]) {
      expect(taskTargetKey(parseTaskTarget(key))).toBe(key);
    }
    for (const key of ["squad:", "squad:[1]", "squad:null"]) {
      expect(parseTaskTarget(key)).toEqual({ kind: "squad", members: [] });
    }
  });
});
