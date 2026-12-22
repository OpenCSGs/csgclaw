import {
  authEnvironmentDisplayLabel,
  agenticHubKnowledgeCreateURL,
  authEnvironmentDraftFromPreset,
  authEnvironmentDraftFromStatus,
  authEnvironmentLoginReady,
  authEnvironmentLoginPayload,
  normalizeAuthEnvironmentDraft,
} from "@/models/authEnvironment";
import { emptyAuthStatus } from "@/models/auth";

describe("auth environment model", () => {
  it.each([
    ["https://opencsg.com", "https://opencsg.com/agentichub?view=resources&subview=rag"],
    ["https://opencsg-stg.com", "https://opencsg-stg.com/agentichub?view=resources&subview=rag"],
    ["https://openeast.opencsg.com", "https://openeast.opencsg.com/agentichub?view=resources&subview=rag"],
    ["https://east.example/site/", "https://east.example/site/agentichub?view=resources&subview=rag"],
  ])("links knowledge creation to the signed-in site %s", (base, expected) => {
    expect(agenticHubKnowledgeCreateURL({ ...emptyAuthStatus(), authenticated: true, opencsg_base_url: base })).toBe(
      expected,
    );
  });

  it("uses the selected site before login and production when no valid site is available", () => {
    expect(agenticHubKnowledgeCreateURL(emptyAuthStatus(), authEnvironmentDraftFromPreset("stage"))).toBe(
      "https://opencsg-stg.com/agentichub?view=resources&subview=rag",
    );
    expect(agenticHubKnowledgeCreateURL(null)).toBe("https://opencsg.com/agentichub?view=resources&subview=rag");
    expect(
      agenticHubKnowledgeCreateURL(null, {
        preset: "custom",
        opencsgBaseURL: "javascript:alert(1)",
        csgHubBaseURL: "",
        aiGatewayBaseURL: "",
      }),
    ).toBe("https://opencsg.com/agentichub?view=resources&subview=rag");
  });

  it("uses the production site for Hub requests from a saved preset", () => {
    const draft = normalizeAuthEnvironmentDraft({
      preset: "prod",
      opencsgBaseURL: "https://opencsg.com",
      csgHubBaseURL: "https://hub.opencsg.com",
    });
    expect(authEnvironmentLoginPayload(draft)).toEqual({
      opencsg_base_url: "https://opencsg.com",
      csghub_base_url: "https://opencsg.com",
      ai_gateway_base_url: "https://ai.space.opencsg.com/v1",
    });
  });

  it("builds the stage login payload", () => {
    expect(authEnvironmentLoginPayload(authEnvironmentDraftFromPreset("stage"))).toEqual({
      opencsg_base_url: "https://opencsg-stg.com",
      csghub_base_url: "https://opencsg-stg.com",
      ai_gateway_base_url: "https://opencsg-stg.com/aigateway/v1",
    });
  });

  it("builds the east login payload", () => {
    expect(authEnvironmentLoginPayload(authEnvironmentDraftFromPreset("east"))).toEqual({
      opencsg_base_url: "https://openeast.opencsg.com",
      csghub_base_url: "https://openeast.opencsg.com",
      ai_gateway_base_url: "https://openeast.opencsg.com/aigateway/v1",
    });
  });

  it("migrates stored stage drafts to the current preset URLs", () => {
    expect(
      normalizeAuthEnvironmentDraft({
        preset: "stage",
        opencsgBaseURL: "https://csgclaw.opencsg-stg.com",
        csgHubBaseURL: "https://csgclaw.opencsg-stg.com",
        aiGatewayBaseURL: "https://aigateway.opencsg-stg.com/v1",
      }),
    ).toEqual(authEnvironmentDraftFromPreset("stage"));
  });

  it("derives custom service URLs from the OpenCSG site URL", () => {
    const draft = normalizeAuthEnvironmentDraft({
      preset: "custom",
      opencsgBaseURL: " https://openeast.opencsg.com/ ",
      csgHubBaseURL: "",
      aiGatewayBaseURL: "",
    });

    expect(authEnvironmentLoginPayload(draft)).toEqual({
      opencsg_base_url: "https://openeast.opencsg.com",
      csghub_base_url: "https://openeast.opencsg.com",
      ai_gateway_base_url: "https://openeast.opencsg.com/aigateway/v1",
    });
  });

  it("ignores custom service URL overrides and derives from the site URL", () => {
    const draft = normalizeAuthEnvironmentDraft({
      preset: "custom",
      opencsgBaseURL: " https://openeast.opencsg.com/ ",
      csgHubBaseURL: " https://hub.example.com/ ",
      aiGatewayBaseURL: " https://east.opencsg.com/aigateway/ ",
    });

    expect(authEnvironmentLoginPayload(draft)).toEqual({
      opencsg_base_url: "https://openeast.opencsg.com",
      csghub_base_url: "https://openeast.opencsg.com",
      ai_gateway_base_url: "https://openeast.opencsg.com/aigateway/v1",
    });
  });

  it("hydrates a draft from authenticated status", () => {
    const draft = authEnvironmentDraftFromStatus({
      authenticated: true,
      user_id: "alice",
      user_uuid: "user-1",
      avatar: "",
      opencsg_base_url: "https://opencsg-stg.com",
      base_url: "https://csgclaw.opencsg-stg.com",
      ai_gateway_base_url: "https://aigateway.opencsg-stg.com/v1",
      portal_url: "",
      logged_in_at: "",
    });

    expect(draft.preset).toBe("stage");
  });

  it("hydrates east status from the OpenEast site URL", () => {
    const draft = authEnvironmentDraftFromStatus({
      authenticated: true,
      user_id: "alice",
      user_uuid: "user-1",
      avatar: "",
      opencsg_base_url: "https://openeast.opencsg.com",
      base_url: "https://openeast.opencsg.com",
      ai_gateway_base_url: "https://openeast.opencsg.com/aigateway/v1",
      portal_url: "",
      logged_in_at: "",
    });

    expect(draft).toEqual(authEnvironmentDraftFromPreset("east"));
  });

  it("hydrates custom status without falling back to production service URLs", () => {
    const draft = authEnvironmentDraftFromStatus({
      authenticated: true,
      user_id: "alice",
      user_uuid: "user-1",
      avatar: "",
      opencsg_base_url: "https://east.example.com",
      base_url: "",
      ai_gateway_base_url: "",
      portal_url: "",
      logged_in_at: "",
    });

    expect(draft).toMatchObject({
      preset: "custom",
      opencsgBaseURL: "https://east.example.com",
      csgHubBaseURL: "https://east.example.com",
      aiGatewayBaseURL: "https://east.example.com/aigateway/v1",
    });
  });

  it("shows the selected environment by domain", () => {
    expect(authEnvironmentDisplayLabel(authEnvironmentDraftFromPreset("prod"))).toBe("opencsg.com");
    expect(authEnvironmentDisplayLabel(authEnvironmentDraftFromPreset("east"))).toBe("openeast.opencsg.com");
    expect(
      authEnvironmentDisplayLabel(
        normalizeAuthEnvironmentDraft({
          preset: "custom",
          opencsgBaseURL: "https://east.opencsg.com",
        }),
      ),
    ).toBe("east.opencsg.com");
    expect(authEnvironmentDisplayLabel(normalizeAuthEnvironmentDraft({ preset: "custom" }), "Custom environment")).toBe(
      "Custom environment",
    );
  });

  it("requires a valid HTTP or HTTPS site before login", () => {
    expect(authEnvironmentLoginReady(authEnvironmentDraftFromPreset("prod"))).toBe(true);
    expect(
      authEnvironmentLoginReady({
        preset: "custom",
        opencsgBaseURL: "not-a-url",
        csgHubBaseURL: "",
        aiGatewayBaseURL: "",
      }),
    ).toBe(false);
    expect(
      authEnvironmentLoginReady({
        preset: "custom",
        opencsgBaseURL: "javascript:alert(1)",
        csgHubBaseURL: "",
        aiGatewayBaseURL: "",
      }),
    ).toBe(false);
  });
});
