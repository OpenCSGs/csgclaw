import { describe, expect, it } from "vitest";
import { localFileResolver, directMentionSegments, prepareDirectFiles } from "@/models/directFiles";

describe("Local desktop documents", () => {
  const resolve = (file: File) => (file as File & { path?: string }).path ?? "";
  const agent = { runtime_kind: "codex", sandbox_enabled: false };
  it("requires every group member to be a local runtime", () => {
    const dsh = { runtime_kind: "dsh" };
    expect(localFileResolver(resolve, false, [agent, dsh])).toBe(resolve);
    expect(localFileResolver(resolve, false, [agent])).toBe(resolve);
    expect(localFileResolver(undefined, false, [agent])).toBeUndefined();
    expect(localFileResolver(resolve, true, [agent])).toBeUndefined();
    expect(localFileResolver(resolve, false, [agent, { ...dsh, sandbox_enabled: true }])).toBeUndefined();
    expect(localFileResolver(resolve, false, [agent, undefined])).toBeUndefined();
    expect(localFileResolver(resolve, false, [])).toBeUndefined();
  });
  it("leaves images, other agents and managed history alone", () => {
    const workspace = (path: string, agent_id: string) => ({
      type: "file" as const,
      text: "@short",
      reference: { source: "workspace" as const, agent_id, path, label: "short", name: "short" },
    });
    const keep = [
      workspace("a.JPG", "mine"),
      workspace("b.docx", "other"),
      {
        type: "file" as const,
        text: "@old",
        reference: { source: "attachment" as const, attachment_id: "old", name: "old", label: "old" },
      },
    ];
    expect(directMentionSegments(keep, "mine")).toEqual(keep);
    const local = [workspace("docs/合同.docx", "mine")];
    expect(directMentionSegments(local)).toEqual(local);
    expect(directMentionSegments(local, "mine")).toEqual([{ type: "text", text: '"./docs/合同.docx"' }]);
  });

  it("keeps images but sends only paths for documents", () => {
    const doc = Object.assign(new File(["data"], "test.docx"), { path: "D:\\测试 文件\\test.docx" });
    const img = new File(["image"], "a.png", { type: "image/png" });
    const result = prepareDirectFiles([doc, img], resolve);
    expect(prepareDirectFiles([doc], () => "/Users/me/测试 文件.docx")?.content("")).toBe('"/Users/me/测试 文件.docx"');
    expect(
      prepareDirectFiles([doc], () => {
        throw Error("not on disk");
      }),
    ).toBeNull();
    expect(result?.attachments).toEqual([img]);
    expect(result?.content("read")).toBe('read\n"D:/测试 文件/test.docx"');
    expect(result?.metadata).toEqual({ local_file_paths: true });
    expect(prepareDirectFiles([doc])?.attachments).toEqual([doc]);
    expect(prepareDirectFiles([doc])?.metadata).toBeUndefined();
    expect(prepareDirectFiles([doc], resolve)?.content("")).toBe('"D:/测试 文件/test.docx"');
    expect(prepareDirectFiles([new File(["x"], "no-path")], resolve)).toBeNull();
  });
});
