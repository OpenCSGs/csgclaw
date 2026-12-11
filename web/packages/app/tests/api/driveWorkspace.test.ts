// @vitest-environment-options {"url":"https://gateway.example/"}
import { getPersonalDrive } from "@/api/driveWorkspace";
import { listDriveFiles, uploadDriveFile } from "@/api/driveFiles";

describe("hosted Drive requests", () => {
  const sandbox = "/v1/sandboxes/alice-workspace";
  let base: HTMLBaseElement;
  beforeEach(() => {
    window.history.replaceState(null, "", sandbox + "?jwt=test-launch-token");
    base = document.createElement("base");
    base.href = sandbox + "/";
    document.head.appendChild(base);
  });
  afterEach(() => {
    base.remove();
    window.history.replaceState(null, "", "/");
    vi.restoreAllMocks();
  });

  it("carries the launch credential on metadata, list and upload within the same sandbox", async () => {
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async () => Response.json({ entries: [] }));
    const file = new File(["sample"], "report.txt");
    await getPersonalDrive(new AbortController().signal);
    await listDriveFiles("drive-id", "");
    await uploadDriveFile("drive-id", "report.txt", file);
    expect(fetch.mock.calls).toHaveLength(3);
    for (const [url, init] of fetch.mock.calls) {
      expect(String(url)).toMatch(
        /^https:\/\/gateway\.example\/v1\/sandboxes\/alice-workspace\/api\/v1\/local\/drive\//,
      );
      expect(String(url)).not.toContain("test-launch-token");
      expect(init).toMatchObject({
        method: "POST",
        mode: "same-origin",
        redirect: "error",
        referrerPolicy: "no-referrer",
      });
      expect(new Headers(init?.headers).get("X-CSGClaw-Hub-Token")).toBe("test-launch-token");
    }
    expect(fetch.mock.calls[2][1]?.body).toBe(file);
  });

  it.each([
    [sandbox, sandbox + "/"],
    [sandbox + "?jwt=test-launch-token", "/v1/sandboxes/other/"],
    [sandbox + "?jwt=test-launch-token", "https://other.example" + sandbox + "/"],
    ["/v1/shared/sandboxes/demo?jwt=test-launch-token", "/v1/shared/sandboxes/demo/"],
  ])("omits the credential for page %s with base %s", async (page, baseURL) => {
    window.history.replaceState(null, "", page);
    base.href = baseURL;
    const fetch = vi.spyOn(globalThis, "fetch").mockResolvedValue(Response.json({}));
    await getPersonalDrive(new AbortController().signal);
    expect(new Headers(fetch.mock.calls[0][1]?.headers).has("X-CSGClaw-Hub-Token")).toBe(false);
  });
});
