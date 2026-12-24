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
  test("reports a prefix before the server finishes a range", async () => {
    let controller!: ReadableStreamDefaultController<Uint8Array>;
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        controller = c;
      },
    });
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(stream, {
          status: 206,
          headers: { ETag: tag, "Content-Range": "bytes 10-12/13", "Content-Length": "3" },
        }),
      ),
    );
    const report = vi.fn();
    const result = readDownloadPart(session, 10, 13, new AbortController().signal, report);
    controller.enqueue(Uint8Array.of(1));
    await vi.waitFor(() => expect(report).toHaveBeenCalledWith(Uint8Array.of(1)));
    controller.enqueue(Uint8Array.of(2, 3));
    controller.close();
    expect(new Uint8Array(await result)).toEqual(Uint8Array.of(1, 2, 3));
  });
  test("rejects overlong payloads even if the declared size is correct", async () => {
    await expect(read(206, "bytes 10-12/13", tag, 4)).rejects.toMatchObject({ code: "drive_download_changed" });
  });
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
