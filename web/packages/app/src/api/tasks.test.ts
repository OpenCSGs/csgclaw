import { afterEach, describe, expect, it, vi } from "vitest";
import type { Mock } from "vitest";
import { createTeamRequest, deleteTeamRequest, updateTeamRequest } from "./tasks";

function mockFetch(): Mock<typeof fetch> {
  const fetchMock = vi.fn<typeof fetch>(
    async () =>
      new Response(
        JSON.stringify({
          created_at: "2026-06-10T00:00:00Z",
          id: "team-1",
          lead_agent_id: "u-manager",
          member_agent_ids: ["u-worker"],
          status: "active",
          title: "release",
          updated_at: "2026-06-10T00:00:00Z",
        }),
        { status: 201 },
      ),
  );
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("tasks API", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("creates teams with agent id request fields", async () => {
    const fetchMock = mockFetch();

    await createTeamRequest({
      request_id: "same-create",
      template_id: "local.research-team",
      expected_template_uid: "research-uid",
      expected_revision: 2,
      expected_updated_at: "2026-12-10T00:00:00.123456789Z",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-worker"],
      title: "release",
      description: "Release team",
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "api/v1/teams",
      expect.objectContaining({
        method: "POST",
      }),
    );
    const init = fetchMock.mock.calls[0]?.[1];
    const body = JSON.parse(String(init?.body));
    expect(body).toMatchObject({
      request_id: "same-create",
      template_id: "local.research-team",
      expected_template_uid: "research-uid",
      expected_revision: 2,
      expected_updated_at: "2026-12-10T00:00:00.123456789Z",
      lead_agent_id: "u-manager",
      member_agent_ids: ["u-worker"],
      title: "release",
      description: "Release team",
    });
    expect(body).not.toHaveProperty("channel");
    expect(body).not.toHaveProperty("room_id");
    expect(body).not.toHaveProperty("lead_participant_id");
    expect(body).not.toHaveProperty("member_participant_ids");
  });

  it("returns skipped template resources grouped by team member", async () => {
    const fetchMock = vi.fn<typeof fetch>(
      async () =>
        new Response(
          JSON.stringify({
            id: "team-1",
            title: "Research",
            lead_agent_id: "agent-lead",
            status: "active",
            skipped_resources_by_member: [
              { member_id: "lead", member_name: "Research lead", resources: [{ type: "mcp", name: "Docs" }] },
            ],
          }),
          { status: 201 },
        ),
    );
    vi.stubGlobal("fetch", fetchMock);

    const created = await createTeamRequest({ template_id: "alice.research-team", title: "Research" });

    expect(created.skipped_resources_by_member).toEqual([
      { member_id: "lead", member_name: "Research lead", resources: [{ type: "mcp", name: "Docs" }] },
    ]);
  });

  it("updates team members by team id", async () => {
    const fetchMock = mockFetch();

    await updateTeamRequest("team-1", {
      member_agent_ids: ["u-worker", "u-qa"],
      description: "",
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "api/v1/teams/team-1",
      expect.objectContaining({
        method: "PATCH",
      }),
    );
    const init = fetchMock.mock.calls[0]?.[1];
    expect(JSON.parse(String(init?.body))).toMatchObject({
      member_agent_ids: ["u-worker", "u-qa"],
      description: "",
    });
  });

  it("sends descriptions on creation and distinguishes omitted from cleared descriptions on update", async () => {
    const fetchMock = mockFetch();
    await createTeamRequest({ title: "QA", description: "Regression testing" });
    expect(JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body))).toMatchObject({ description: "Regression testing" });
    await updateTeamRequest("team-1", { title: "QA team" });
    expect(JSON.parse(String(fetchMock.mock.calls[1]?.[1]?.body))).not.toHaveProperty("description");
    await updateTeamRequest("team-1", { description: "" });
    expect(JSON.parse(String(fetchMock.mock.calls[2]?.[1]?.body))).toEqual({ description: "" });
  });

  it("deletes teams by team id", async () => {
    const fetchMock = vi.fn<typeof fetch>(async () => new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetchMock);

    await deleteTeamRequest("team-1");

    expect(fetchMock).toHaveBeenCalledWith(
      "api/v1/teams/team-1",
      expect.objectContaining({
        method: "DELETE",
      }),
    );
  });
});
