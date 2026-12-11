import { describe, expect, it } from "vitest";
import {
  addRow,
  buildFlow,
  flowLayers,
  flowProgress,
  maxFlowRows,
  moveRow,
  presetRows,
  removeRow,
  rowsValid,
  type FlowRow,
} from "./scionFlow";

const titles = {
  plan: "计划",
  build: "实现",
  accept: "验收",
  lead: "统筹拆解",
  task: (n: number) => `子任务 ${n}`,
};

describe("scionFlow model", () => {
  it("builds linear presets and chains dependencies in order", () => {
    const owners = ["u-lead", "u-dev", "u-qa"];
    const rows = presetRows("linear", owners, titles);
    expect(rows).toHaveLength(3);
    expect(rows[2].human_review).toBe(true);

    const flow = buildFlow("linear", rows);
    expect(flow.kind).toBe("linear");
    expect(flow.stages.map((s) => s.depends_on ?? [])).toEqual([[], ["s1"], ["s2"]]);
    expect(flowLayers(flow.stages).map((layer) => layer.map((s) => s.id))).toEqual([["s1"], ["s2"], ["s3"]]);
  });

  it("builds pyramid presets with one root, parallel middle tasks, and one consolidation stage", () => {
    const owners = ["u-lead", "u-dev", "u-qa"];
    const rows = presetRows("pyramid", owners, titles);
    expect(rows.map((r) => r.owner)).toEqual(["u-lead", "u-dev", "u-qa", "u-lead"]);

    const flow = buildFlow("pyramid", rows);
    expect(flow.stages.map((s) => s.depends_on ?? [])).toEqual([[], ["s1"], ["s1"], ["s2", "s3"]]);
    expect(flowLayers(flow.stages).map((layer) => layer.map((s) => s.id))).toEqual([["s1"], ["s2", "s3"], ["s4"]]);
  });

  it("inserts new pyramid tasks before the final stage and protects pyramid anchors on remove", () => {
    const owners = ["u-lead", "u-dev", "u-qa"];
    const initial = presetRows("pyramid", owners, titles);
    const expanded = addRow("pyramid", initial, { title: "并行任务 3", owner: "u-dev", human_review: false });
    expect(expanded).toHaveLength(5);
    expect(expanded[expanded.length - 1].id).toBe("s4");
    expect(expanded[expanded.length - 2].title).toBe("并行任务 3");

    // Cannot remove root or final stage of a pyramid.
    expect(removeRow("pyramid", expanded, "s1")).toHaveLength(5);
    expect(removeRow("pyramid", expanded, "s4")).toHaveLength(5);
    // Can remove parallel middle stages until minimum of 3 remains.
    const trimmed = removeRow("pyramid", expanded, "s2");
    expect(trimmed).toHaveLength(4);
    const smallest = removeRow("pyramid", trimmed, "s3");
    expect(smallest).toHaveLength(3);
    expect(removeRow("pyramid", smallest, smallest[1].id)).toHaveLength(3);
  });

  it("reorders linear stages and validates titles, owners, and stage limits", () => {
    const owners = ["u-a", "u-b"];
    const rows: FlowRow[] = [
      { id: "s1", title: "第一步", owner: "u-a", human_review: false },
      { id: "s2", title: "第二步", owner: "u-b", human_review: true },
    ];
    const swapped = moveRow(rows, "s2", -1);
    expect(swapped.map((r) => r.id)).toEqual(["s2", "s1"]);
    expect(rowsValid("linear", swapped, owners)).toBe(true);
    expect(rowsValid("linear", [{ ...rows[0], title: "  " }, rows[1]], owners)).toBe(false);
    expect(rowsValid("linear", [{ ...rows[0], owner: "u-missing" }, rows[1]], owners)).toBe(false);

    let full = rows;
    for (let i = 0; i < maxFlowRows + 3; i++) {
      full = addRow("linear", full, { title: `步骤 ${i}`, owner: "u-a", human_review: false });
    }
    expect(full).toHaveLength(maxFlowRows);
  });

  it("computes completion progress across stages", () => {
    expect(
      flowProgress([
        { id: "s1", title: "A", owner: "u-a", status: "done" },
        { id: "s2", title: "B", owner: "u-b", status: "review" },
        { id: "s3", title: "C", owner: "u-c", status: "waiting" },
      ]),
    ).toEqual({ done: 1, total: 3 });
  });
});
