import { parseReviewPatch, reviewFileEntries, unifiedRows } from "@/models/scionReviewDiff";

it("aligns changed blocks and resets both line counters at each hunk", () => {
  const patch = parseReviewPatch(
    "--- a/a\r\n+++ b/a\r\n@@ -8,3 +9,4 @@\r\n old\r\n-a\r\n-b\r\n+x\r\n+y\r\n+z\r\n@@ -25 +32 @@\r\n-end\r\n+last\r\n",
  )!;
  expect([patch.additions, patch.deletions]).toEqual([4, 3]);
  expect(patch.rows.map((row) => ("header" in row ? row.header : [row.before?.number, row.after?.number]))).toEqual([
    "@@ -8,3 +9,4 @@",
    [8, 9],
    [9, 10],
    [10, 11],
    [undefined, 12],
    "@@ -25 +32 @@",
    [25, 32],
  ]);
  expect(unifiedRows(patch.rows).map((row) => ("header" in row ? "@" : (row.after ?? row.before)?.text))).toEqual([
    "@",
    "old",
    "a",
    "b",
    "x",
    "y",
    "z",
    "@",
    "end",
    "last",
  ]);
});

it("preserves new files, partial patches, and nested directory paths", () => {
  expect(parseReviewPatch("@@ -0,0 +1 @@\n+first\n")?.rows[1]).toMatchObject({ after: { number: 1, text: "first" } });
  expect(parseReviewPatch("+incomplete")).toBeNull();
  const tree = reviewFileEntries([
    { path: "web/src/one.ts", status: "M" },
    { path: "web/src/two.ts", status: "A" },
    { path: "README.md", status: "D" },
  ]);
  expect(tree.map(({ path }) => path)).toEqual(["web", "web/src", "web/src/one.ts", "web/src/two.ts", "README.md"]);
});
