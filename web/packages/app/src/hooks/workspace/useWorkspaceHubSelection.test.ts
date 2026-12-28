import { describe, expect, it } from "vitest";
import type { HubTemplate } from "@/models/hubWorkspace";
import { isAuthoritativeHubTemplateDetail } from "./useWorkspaceHubSelection";

const member = {
  id: "member-1",
  name: "Writer",
  path: "agents/member-1",
};

function teamTemplate(revision: number, profile?: string): HubTemplate {
  return {
    id: "local.team",
    name: "Team",
    template_type: "team",
    revision,
    team: {
      title: "Team",
      lead_member_id: member.id,
      members: [{ ...member, ...(profile ? { agent: { description: profile } } : {}) }],
    },
  };
}

describe("isAuthoritativeHubTemplateDetail", () => {
  it("uses detail while the template list has not loaded yet", () => {
    expect(isAuthoritativeHubTemplateDetail(teamTemplate(1, "Writer V1 profile"), null, false)).toBe(true);
  });

  it("does not show the previous team revision when the restored detail fetch fails", () => {
    const previousDetail = teamTemplate(2, "Writer V2 profile");
    const restoredSummary = teamTemplate(1);

    expect(isAuthoritativeHubTemplateDetail(previousDetail, restoredSummary, false)).toBe(false);
  });

  it("accepts hydrated details for the restored team revision", () => {
    const restoredDetail = teamTemplate(1, "Writer V1 profile");
    const restoredSummary = teamTemplate(1);

    expect(isAuthoritativeHubTemplateDetail(restoredDetail, restoredSummary, false)).toBe(true);
  });

  it("accepts a newer remote detail only after a successful fetch", () => {
    const cachedSummary = { ...teamTemplate(1), source: { kind: "remote" } };
    const currentManifest = { ...teamTemplate(2, "Editor profile"), source: { kind: "remote" } };

    expect(isAuthoritativeHubTemplateDetail(currentManifest, cachedSummary, false)).toBe(false);
    expect(isAuthoritativeHubTemplateDetail(currentManifest, cachedSummary, false, true)).toBe(true);
  });

  it("does not use a detail older than the selected team summary", () => {
    const selectedSummary = { ...teamTemplate(2), source: { kind: "remote" } };
    const olderDetail = { ...teamTemplate(1, "Writer V1 profile"), source: { kind: "remote" } };

    expect(isAuthoritativeHubTemplateDetail(olderDetail, selectedSummary, false, true)).toBe(false);
  });
});
