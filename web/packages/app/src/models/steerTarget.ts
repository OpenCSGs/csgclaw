// Only the fields the steer rule depends on. Keeping this structural lets the
// workspace hook and the conversation pane share one rule without importing
// each other's view types.
export type SteerCandidate = {
  id: string;
  participantID?: string;
  leaseID?: string;
  // Advertised by the lease when the turn's runtime reads mid-turn guidance.
  canSteer?: boolean;
  threadRootID?: string;
  roomID?: string;
};

/**
 * Rows that can receive guidance for a room-level turn: a live participant,
 * with a lease (the server refuses guidance that does not name one) on a
 * runtime that accepts it, in a room turn rather than a thread turn, in this
 * room (or a row that predates the room field).
 */
export function steerCandidates<T extends SteerCandidate>(
  participants: readonly T[],
  roomID: string,
): T[] {
  return participants.filter(
    (participant) =>
      Boolean(participant.participantID) &&
      Boolean(participant.leaseID?.trim()) &&
      participant.canSteer === true &&
      !participant.threadRootID &&
      (!participant.roomID || participant.roomID === roomID),
  );
}

/**
 * Compares two ids as the same participant while keeping the stable hash suffix.
 *
 * `localIdentitiesMatch` strips that suffix, which makes `pt-manager-cafebabe`
 * and `pt-manager-deadbeef` the same identity. For a steer target that is the
 * exact confusion we must not make: they are different participants, and
 * accepting the match delivers guidance, with the lookalike's perfectly valid
 * lease, to a worker the user never configured. Two ids that both carry a suffix
 * are therefore never equal unless the whole id matches; only an id without a
 * suffix may match one that has it.
 */
export function steerIdentitiesMatch(
  left: string | null | undefined,
  right: string | null | undefined,
): boolean {
  const a = steerIdentityKey(left);
  const b = steerIdentityKey(right);
  if (!a || !b) {
    return false;
  }
  if (a === b) {
    return true;
  }
  const suffixA = a.match(STABLE_HASH_SUFFIX);
  const suffixB = b.match(STABLE_HASH_SUFFIX);
  if (suffixA && suffixB) {
    return false;
  }
  if (!suffixA && !suffixB) {
    return false;
  }
  return (suffixA ? suffixA[1] : a) === (suffixB ? suffixB[1] : b);
}

const STABLE_HASH_SUFFIX = /^(.*)-[0-9a-f]{8}$/;

function steerIdentityKey(id: string | null | undefined): string {
  return String(id ?? "")
    .trim()
    .replace(/^(user-|agent-|pt-|u-)+/, "");
}

/** A row's identity, preferring the participant id over the row id. */
function steerRowIdentity(row: SteerCandidate): string {
  return String(row.participantID ?? "").trim() || String(row.id ?? "").trim();
}

/**
 * Single source of truth for "which turn does the composer steer?".
 *
 * A configured manager is authoritative: when the manager is idle, in another
 * room, or inside a thread turn, there is no steer target, and we must not fall
 * back to whichever worker happens to be running. The single-candidate fallback
 * only applies while the room has no manager identity at all.
 */
export function resolveSteerTarget<T extends SteerCandidate>(
  participants: readonly T[],
  managerID: string | null | undefined,
  roomID: string,
): T | undefined {
  const manager = String(managerID ?? "").trim();
  if (manager) {
    // Resolve the configured manager on the unfiltered list first. Filtering by
    // capability before resolving would drop a manager that cannot steer and
    // then let a hash-lookalike row win the fallback, sending guidance to a
    // worker the user never configured. Once the identity is resolved, the
    // manager's own eligibility decides, and it decides alone.
    //
    // The claiming rows must all belong to one identity: zero rows means the
    // manager is idle, and rows from two different participants mean the id is
    // ambiguous. Both answer "no target" rather than picking a row, because
    // either pick is a guess about who the user meant.
    const configured = participants.filter(
      (participant) =>
        steerIdentitiesMatch(participant.participantID, manager) ||
        steerIdentitiesMatch(participant.id, manager),
    );
    if (configured.length === 0) {
      return undefined;
    }
    // One row per active lease means a manager that runs a room turn and a
    // thread turn at the same time appears here twice. That is one identity, not
    // ambiguity: only rows from two different participants mean the configured
    // id cannot be resolved, and those still answer "no target". Compare the
    // normalized key, not `steerIdentitiesMatch`: that match is intentionally
    // non-transitive (an unsuffixed id matches any suffixed id with the same
    // base), so an unsuffixed row would otherwise vouch for a suffixed worker
    // and send guidance to a participant the user never configured.
    const claimedKey = steerIdentityKey(steerRowIdentity(configured[0]));
    if (configured.some((row) => steerIdentityKey(steerRowIdentity(row)) !== claimedKey)) {
      return undefined;
    }
    // Thread turns are not steerable; a single room turn among the manager's
    // rows is the target, and two room turns are ambiguous.
    const roomTargets = steerCandidates(configured, roomID);
    return roomTargets.length === 1 ? roomTargets[0] : undefined;
  }
  const candidates = steerCandidates(participants, roomID);
  return candidates.length === 1 ? candidates[0] : undefined;
}
