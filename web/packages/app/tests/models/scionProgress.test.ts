import { roomProgress, scionFailure, scionSummaryText } from "@/models/scionProgress";
const issue = { title: "Write", number: 1, layer: 0, critical: false, state: "open", board_lane: "ready" };
const repo = "user/acme/demo";
const revision = "a".repeat(66);
it("includes only linked issues and direct dependencies and blocks premature review", () => {
  const result = roomProgress(
    [
      { ...issue, linked_to_room: true },
      { ...issue, number: 2, workspace_commit: revision, board_lane: "review" },
      { ...issue, number: 3 },
    ],
    [
      { from: 1, to: 2, kind: "blocked_by" },
      { from: 2, to: 3, kind: "blocked_by" },
    ],
    repo,
  );
  expect(result.map((row) => row.issue.number)).toEqual([1, 2]);
  expect(result[1]).toMatchObject({ pending: [1], state: "Blocked", linked: false, revision: "" });
});
it("does not promote a draft, a claim or cancellation into a delivery", () => {
  const review = { ...issue, linked_to_room: true, board_lane: "review", workspace_commit: revision };
  for (const input of [
    { ...review, claim: { agent_name: "dev", last_progress: "" } },
    { ...review, workspace_commit: "abc" },
    { ...review, state: "closed", close_reason: "not_planned" as const },
  ])
    expect(roomProgress([input], [], repo)[0].revision).toBe("");
  expect(roomProgress([review], [], repo)[0].revision).toBe(revision);
});
it("keeps failure status scoped to the participant until a later reply", () => {
  const messages = [
    {
      sender_id: "dev",
      content: "",
      metadata: { csgclaw: { runtime_error: true, error_code: "rate_limit_exceeded" } },
    },
    { sender_id: "qa", content: "ok" },
  ];
  expect(scionFailure(messages)?.key).toBe("scionRatePause");
  expect(scionFailure([...messages, { sender_id: "dev", content: "done" }])).toBeUndefined();
});
it("repairs generated links without rewriting code or unrelated text", () => {
  const url = "https://scion.opencsg.com/acme/demo/issues/1";
  expect(scionSummaryText("summary\\n- " + url + "\\n- " + url + "\\n\\nDone")).toBe(
    "summary\n- " + url + "\n- " + url + "\nDone",
  );
  expect(scionSummaryText("`" + url + "\\n`")).toBe("`" + url + "\\n`");
  expect(scionSummaryText("test\\n- more")).toBe("test\\n- more");
});
