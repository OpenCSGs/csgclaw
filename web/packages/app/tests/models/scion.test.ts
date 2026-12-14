import { expect, it } from "vitest";
import type { IMUser } from "@/models/conversations";
import { scionMentionableAgents } from "@/models/scion";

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
