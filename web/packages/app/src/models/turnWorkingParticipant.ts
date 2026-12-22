import { localIdentitiesMatch, threadRootID, type IMMessage } from "./conversations";
import { parseTurnProgress, progressActive } from "./turnProgress";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane/types";

// A terminal message also replaces its pending row while the work lease is
// being released, but must never acquire a stop control for a later request.
export function turnParticipantBinding(
  message: IMMessage,
  roomID: string,
  participants: readonly ConversationWorkingParticipant[],
  progress = parseTurnProgress(message),
) {
  if (!participants.length || !progress) return undefined;
  let requestID = "";
  for (const key of ["csgclaw", "codex"]) {
    const metadata = message.metadata?.[key];
    if (
      metadata &&
      typeof metadata === "object" &&
      "request_id" in metadata &&
      typeof metadata.request_id === "string" &&
      metadata.request_id
    ) {
      requestID = metadata.request_id;
      break;
    }
  }
  if (!requestID) return undefined;
  const thread = threadRootID(message);
  const matches = participants.filter(
    (participant) =>
      participant.roomID === roomID &&
      participant.requestID === requestID &&
      localIdentitiesMatch(participant.id, message.sender_id) &&
      (participant.threadRootID || "") === thread,
  );
  if (matches.length !== 1) return undefined;
  const participant = matches[0];
  return { participant, control: progressActive(progress) ? participant : undefined };
}
