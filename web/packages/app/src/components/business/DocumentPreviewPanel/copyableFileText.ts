import { readPreviewBlob } from "./previewSource";
import { documentPreviewKind, formatPreviewText } from "./previewTypes";

// Ask the existing ranged file endpoint for one extra byte, so a large file
// never silently replaces the clipboard with a partial document.
const maxClipboardBytes = 8 * 1024 * 1024;

export async function copyableFileText(name: string, url: string) {
  const blob = await readPreviewBlob(
    { name, id: url, downloadURL: url, mediaType: "", sizeBytes: 0 },
    new AbortController().signal,
    maxClipboardBytes + 1,
  );
  if (blob.size > maxClipboardBytes) throw new Error("Document exceeds clipboard limit");
  const buffer = await blob.arrayBuffer();
  const kind = documentPreviewKind({ name, mediaType: blob.type }, buffer);
  if (kind === "docx") {
    const [mammoth, { prepareDocxData }] = await Promise.all([import("mammoth"), import("./docxData")]);
    const result = await mammoth.extractRawText({ arrayBuffer: await prepareDocxData(buffer) });
    return result.value;
  }
  if (!["text", "markdown", "html"].includes(kind)) throw new Error("Unsupported clipboard format");
  const text = formatPreviewText(buffer, "", { contentType: blob.type });
  if ((!text && buffer.byteLength) || text.includes("\0")) throw new Error("Invalid text file");
  return text;
}
