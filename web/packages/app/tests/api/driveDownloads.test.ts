import { readDownloadPart } from "@/api/driveDownloads";

const session = { id: "d".repeat(32), driveID: "drive/1", version: "b".repeat(64) };
const tag = '"' + session.version + '"';

describe("download range validation", () => {
  afterEach(() => vi.unstubAllGlobals());
  function read(status: number, range: string, etag = tag, bytes = 3) {
    const fetchPart = vi.fn().mockResolvedValue(
      new Response(new Uint8Array(bytes), {
        status,
        headers: {
          ETag: etag,
          "Content-Range": range,
          "Content-Length": "3",
        },
      }),
    );
    vi.stubGlobal("fetch", fetchPart);
    const signal = new AbortController().signal;
    const result = readDownloadPart(session, 10, 13, signal);
    expect(fetchPart).toHaveBeenCalledWith(expect.stringContaining("drive_id=drive%2F1"), {
      headers: { "If-Match": tag, Range: "bytes=10-12" },
      signal,
    });
    return result;
  }
  test("accepts exactly the requested range", async () => {
    expect((await read(206, "bytes 10-12/13")).byteLength).toBe(3);
  });
  test.each([
    [200, "bytes 10-12/13", tag],
    [206, "bytes 0-2/13", tag],
    [206, "bytes 10-12/13", '"replacement"'],
  ] as const)("rejects a full response, a wrong range or a changed version %s %s %s", async (status, range, etag) => {
    await expect(read(status, range, etag)).rejects.toMatchObject({ code: "drive_download_changed" });
  });
  test("retries a truncated response without advancing", async () => {
    await expect(read(206, "bytes 10-12/13", tag, 2)).rejects.toMatchObject({ status: 0 });
  });
});
