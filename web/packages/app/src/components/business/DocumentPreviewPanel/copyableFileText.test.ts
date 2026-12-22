import { afterEach, expect, it, vi } from "vitest";
import { copyableFileText } from "./copyableFileText";
import JSZip from "jszip";

// Vitest loads the Node build, which accepts Buffer instead of the browser
// ArrayBuffer input. Run the same parser in both environments.
vi.mock("mammoth", async (original) => {
  const parser = await original<typeof import("mammoth")>();
  return {
    extractRawText: ({ arrayBuffer }: { arrayBuffer: ArrayBuffer }) =>
      parser.extractRawText({ buffer: Buffer.from(arrayBuffer) }),
  };
});

afterEach(() => vi.unstubAllGlobals());
function serve(data: BodyInit, contentType: string) {
  const fetch = vi.fn().mockResolvedValue(new Response(data, { headers: { "Content-Type": contentType } }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
it("preserves source text verbatim and limits the transfer", async () => {
  const text = '{"a": 2}\n';
  const fetch = serve(text, "application/json");
  expect(await copyableFileText("data.json", "/content")).toBe(text);
  expect(fetch).toHaveBeenCalledWith("/content", expect.objectContaining({ headers: { Range: "bytes=0-8388608" } }));
});
it("rejects binary data and truncated files", async () => {
  serve(new Uint8Array([0, 1, 2]), "application/octet-stream");
  await expect(copyableFileText("data.bin", "/file")).rejects.toThrow();
  serve(new Uint8Array(8388609), "text/plain");
  await expect(copyableFileText("data.txt", "/file")).rejects.toThrow(/limit/);
});
it("extracts the text of a DOCX on demand", async () => {
  const zip = new JSZip();
  zip.file(
    "word/document.xml",
    '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>合同内容</w:t></w:r></w:p></w:body></w:document>',
  );
  serve(
    await zip.generateAsync({ type: "arraybuffer" }),
    "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  );
  expect((await copyableFileText("合同.docx", "/document")).trim()).toBe("合同内容");
});
