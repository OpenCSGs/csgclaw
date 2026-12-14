import type { AttachmentPreviewItem } from "@/models/attachments";
import { documentPreviewKind, previewTypeSampleSize } from "./previewTypes";

export async function readPreviewBlob(item: AttachmentPreviewItem, signal: AbortSignal, limit?: number) {
  if (item.file) return limit ? item.file.slice(0, limit, item.file.type) : item.file;
  const response = await fetch(item.previewURL || item.downloadURL || "", {
    credentials: "same-origin",
    signal,
    ...(limit && { headers: { Range: `bytes=0-${limit - 1}` } }),
  });
  if (!response.ok) throw new Error(`File preview failed with status ${response.status}`);
  return response.blob();
}

export async function loadDocumentPreview(item: AttachmentPreviewItem, signal: AbortSignal) {
  const limit = previewTypeSampleSize(item);
  const sample = limit ? await (await readPreviewBlob(item, signal, limit)).arrayBuffer() : undefined;
  const kind = documentPreviewKind(item, sample);
  if (kind === "video" || kind === "audio") {
    return {
      blob: item.file,
      url: item.previewURL || item.downloadURL || "",
      data: sample ?? new ArrayBuffer(0),
      contentType: item.mediaType,
    };
  }
  const blob = await readPreviewBlob(item, signal);
  return {
    blob,
    url: "",
    data: kind === "image" ? new ArrayBuffer(0) : await blob.arrayBuffer(),
    contentType: blob.type,
  };
}
