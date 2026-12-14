import { request } from "./client";

export function transcribeAgentAudio(agentID: string, file: Blob, signal: AbortSignal): Promise<{ text: string }> {
  const type = file.type.split(";")[0];
  const extension = type === "audio/mp4" ? "m4a" : type === "audio/ogg" ? "ogg" : "webm";
  const body = new FormData();
  body.set("file", file, `recording.${extension}`);
  return request(`/api/v1/agents/${encodeURIComponent(agentID)}/audio/transcriptions`, {
    method: "POST",
    body,
    signal,
  });
}
