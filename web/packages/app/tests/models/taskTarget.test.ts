import { describe, expect, it } from "vitest";
import { parseTaskTarget, taskTargetKey } from "@/pages/StartTaskPage/taskTarget";

describe("start task target keys", () => {
  it("distinguishes squads by membership and round-trips IDs with separators", () => {
    const key = taskTargetKey({ kind: "squad", members: ["b", "a:1,2", "b"] });
    expect(key).toBe(taskTargetKey({ kind: "squad", members: ["a:1,2", "b"] }));
    expect(key).not.toBe(taskTargetKey({ kind: "squad", members: ["a:1", "2", "b"] }));
    expect(parseTaskTarget(key)).toEqual({ kind: "squad", members: ["a:1,2", "b"] });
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
