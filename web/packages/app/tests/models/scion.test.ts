import { expect, it } from "vitest";
import type { IMUser } from "@/models/conversations";
import { scionMentionableAgents, scionRepositoryChoices } from "@/models/scion";

it("ranks repository name matches ahead of namespace matches and retains server order without timestamps", () => {
  const repos = ["demo/tools", "org/micro-demo", "org/demo-2", "org/demo"];
  expect(scionRepositoryChoices(repos, undefined, [], "", "recent").map((item) => item.repo)).toEqual(repos);
  expect(scionRepositoryChoices(repos, {}, [], "DEMO", "recent").map((item) => item.repo)).toEqual([
    "org/demo",
    "org/demo-2",
    "org/micro-demo",
    "demo/tools",
  ]);
});

it("limits issue comment mentions to other active room agents and skips on-demand rooms", () => {
  const dev = { id: "dev", role: "agent" };
  const users = new Map<string, IMUser>([
    ["dev", dev],
    ["me", { id: "me", role: "agent" }],
    ["other", { id: "other", role: "agent" }],
    ["archived", { id: "archived", role: "agent", agent_state: "archived" }],
    ["owner", { id: "owner", role: "human" }],
  ]);
  const room = { id: "room", members: ["dev", "me", "archived", "owner", "missing"], messages: [] };
  expect(scionMentionableAgents(room, users, "me")).toEqual([dev]);
  expect(scionMentionableAgents({ ...room, type: "on_demand" }, users, "me")).toEqual([]);
});
