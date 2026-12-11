import { matchAgentSkillShorthand } from "@/api/agentResources";

afterEach(() => vi.unstubAllGlobals());

function skillPage(items: { id: string; name: string; enabled: boolean }[], nextCursor?: string) {
  return Response.json({
    items,
    total: items.length,
    list_revision: "test",
    has_more: Boolean(nextCursor),
    next_cursor: nextCursor,
  });
}

it("searches the target Agent's enabled skills and matches the full ID across pages", async () => {
  const fetcher = vi
    .fn()
    .mockResolvedValueOnce(skillPage([{ id: "other/Users/review", name: "review", enabled: true }], "next"))
    .mockResolvedValueOnce(skillPage([{ id: "Users/review", name: "review", enabled: true }]));
  vi.stubGlobal("fetch", fetcher);

  expect(await matchAgentSkillShorthand("/Users/review 检查", "target", true)).toBe("Users/review");

  const first = new URL(fetcher.mock.calls[0][0], "https://local.test");
  expect(first.pathname).toBe("/api/v1/agents/target/resources");
  expect(first.searchParams.get("search")).toBe("Users/review");
  expect(first.searchParams.get("enabled")).toBe("true");
  const second = new URL(fetcher.mock.calls[1][0], "https://local.test");
  expect(second.searchParams.get("cursor")).toBe("next");
});

it("ignores partial and disabled matches and skips lookups for regular messages and built-in commands", async () => {
  const fetcher = vi.fn().mockResolvedValue(
    skillPage([
      { id: "team/review", name: "review", enabled: true },
      { id: "review", name: "review", enabled: false },
    ]),
  );
  vi.stubGlobal("fetch", fetcher);

  expect(await matchAgentSkillShorthand("/review 检查", "target", false)).toBe("");
  expect(await matchAgentSkillShorthand("检查 /review", "target", false)).toBe("");
  expect(await matchAgentSkillShorthand("/new 检查", "target", false)).toBe("");
  expect(fetcher).toHaveBeenCalledTimes(1);
});
