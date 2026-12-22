import { issueDependencies } from "@/models/scionIssues";
import { issueLayout, issueHeight } from "@/components/business/ScionFlowGraph/issueLayout";

it("uses prerequisite → dependent edges and deduplicates older issue relations", () => {
  const issue = { title: "Task", board_lane: "ready", state: "open", layer: 0, critical: false };
  const { blockers, criticalEdges } = issueDependencies(
    [
      { ...issue, number: 1, relations: [{ kind: "blocks", number: 2, state: "open" }] },
      { ...issue, number: 2 },
    ],
    [
      { from: 1, to: 2, kind: "blocked_by", critical: true, to_repo: "user/acme/demo" },
      { from: 2, to: 1, kind: "blocked_by", from_repo: "user/other/demo" },
      { from: 2, to: 1, kind: "related" },
      { from: 2, to: 2, kind: "blocked_by" },
      { from: 3, to: 2, kind: "blocked_by" },
    ],
    "acme/demo",
  );
  expect(blockers.get(1)).toEqual(new Set());
  expect(blockers.get(2)).toEqual(new Set([1]));
  expect(criticalEdges).toEqual(new Set(["1>2"]));
});

it("keeps disconnected chains apart and preserves Scion layer numbers in a filtered graph", () => {
  const stage = (id: string, layer: number, ...depends_on: string[]) => ({
    id,
    title: id,
    owner: "",
    layer,
    depends_on,
  });
  const layout = issueLayout([stage("a", 1), stage("b", 1), stage("c", 2, "a"), stage("d", 2, "b"), stage("e", 0)]);
  expect(layout.columns).toEqual([1, 2]);
  expect(layout.linked.map((s) => s.id)).toEqual(["a", "c", "b", "d"]);
  expect(layout.standalone.map((s) => s.id)).toEqual(["e"]);
  const { positions } = layout;
  expect(positions.get("a")!.y).toBe(positions.get("c")!.y);
  expect(positions.get("b")!.y).toBeGreaterThan(positions.get("a")!.y + issueHeight);
  expect(issueLayout([stage("a", 0), stage("b", 0, "a")]).columns).toEqual([0, 1]);
});
