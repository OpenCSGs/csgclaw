import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import {
  fetchParticipantWorkServerClock,
  stopParticipantWorkByRequestRequest,
  stopParticipantWorkRequest,
} from "@/api/im";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane";
import { agentRuntimeKind, type AgentLike } from "@/models/agents";
import {
  agentMatchesUser,
  buildUsersById,
  localIdentitiesMatch,
  resolveUserByLocalIdentity,
  threadRootID,
} from "@/models/conversations";
import type { IMMessage, IMServerEvent, IMUser, ParticipantWorkUpdate } from "@/models/conversations";
import { parseTurnProgress, progressActive } from "@/models/turnProgress";
import { turnRequestID, turnStopFallbacks } from "@/models/turnWorkingParticipant";
import {
  activeParticipantWorkForRoom,
  createParticipantWorkState,
  nextParticipantWorkDeadline,
  participantWorkReducer,
} from "./participantWorkState";

// Stop requests for lease-less fallback turns are keyed by room + sender +
// request so they cannot collide with the lease id key space, and two agents
// answering the same source message keep independent stop state.
const REQUEST_STOP_KEY_PREFIX = "request:";
// Store a stable error code so the shared localizeAPIError path can render it
// in either locale instead of leaking a hard-coded English sentence.
const TURN_STOP_REQUEST_FAILED = "turn_stop_request_failed";
function requestStopPrefix(roomID: string): string {
  return `${REQUEST_STOP_KEY_PREFIX}${roomID}:`;
}
function requestStopKey(roomID: string, requestID: string, senderID = "", threadRootIDValue = ""): string {
  return `${requestStopKeyPrefixWithSender(roomID, senderID)}${requestID}:${threadRootIDValue}`;
}
function requestStopKeyPrefixWithSender(roomID: string, senderID: string): string {
  return `${requestStopPrefix(roomID)}${senderID}:`;
}

// A request-scoped stop state is transient: the terminal progress snapshot
// normally clears it, and this bound also releases it when a released runtime
// crashes before writing one. Otherwise the fallback stop button hangs forever.
const REQUEST_STOP_TTL_MS = 30_000;

type StopRequestEntry = { error?: string; expiresAt?: number; state: "sending" | "accepted" | "unavailable" };

function stopRequestWithTTL(entry: StopRequestEntry): StopRequestEntry {
  return { ...entry, expiresAt: Date.now() + REQUEST_STOP_TTL_MS };
}

function activeStopRequest(entry: StopRequestEntry | undefined, now = Date.now()): StopRequestEntry | undefined {
  if (!entry) {
    return undefined;
  }
  // 404 "unavailable" entries stay hidden until the request itself clears;
  // every other request-scoped entry must carry an expiry so a dropped or
  // legacy entry cannot hide the fallback stop control forever.
  if (entry.state === "unavailable") {
    return entry;
  }
  if (entry.expiresAt === undefined || entry.expiresAt <= now) {
    return undefined;
  }
  return entry;
}

type UseParticipantWorkStatusArgs = {
  agents: readonly AgentLike[];
  users: readonly IMUser[];
};

export type ParticipantWorkStatus = {
  handleRealtimeEvent: (event: IMServerEvent) => void;
  hasObservedWorkLease: (participantID: string | null | undefined) => boolean;
  stopWorkingTurn: (participant: ConversationWorkingParticipant, scope?: "all") => Promise<void>;
  workingParticipantsForRoom: (
    roomID: string | null | undefined,
    messages?: readonly IMMessage[],
  ) => ConversationWorkingParticipant[];
};

export function useParticipantWorkStatus({ agents, users }: UseParticipantWorkStatusArgs): ParticipantWorkStatus {
  const [state, dispatch] = useReducer(participantWorkReducer, undefined, createParticipantWorkState);
  const [stopRequests, setStopRequests] = useState<Record<string, StopRequestEntry>>({});
  const serverClock = useRef<Awaited<ReturnType<typeof fetchParticipantWorkServerClock>>>(undefined);
  const awaitingInitialClock = useRef(true);
  const pendingWork = useRef(new Map<string, ParticipantWorkUpdate>());
  const observedLeaseIdentitiesRef = useRef(new Set<string>());
  const usersById = useMemo(() => buildUsersById(users), [users]);

  useEffect(() => {
    const deadlines = Object.values(stopRequests).flatMap((entry) =>
      entry.state === "unavailable" ? [] : [entry.expiresAt ?? 0],
    );
    if (!deadlines.length) {
      return;
    }
    const timer = window.setTimeout(
      () => {
        const now = Date.now();
        setStopRequests((current) => {
          let changed = false;
          const next = { ...current };
          Object.entries(current).forEach(([key, entry]) => {
            if (entry.state !== "unavailable" && (entry.expiresAt === undefined || entry.expiresAt <= now)) {
              delete next[key];
              changed = true;
            }
          });
          return changed ? next : current;
        });
      },
      Math.max(0, Math.min(...deadlines) - Date.now() + 1),
    );
    return () => window.clearTimeout(timer);
  }, [stopRequests]);

  useEffect(() => {
    const deadline = nextParticipantWorkDeadline(state);
    if (deadline === null) {
      return;
    }
    const timer = window.setTimeout(
      () => {
        dispatch({ now: Date.now(), type: "clock" });
      },
      Math.max(0, deadline - Date.now()),
    );
    return () => window.clearTimeout(timer);
  }, [state]);

  const applyWork = useCallback((work: ParticipantWorkUpdate) => {
    const receivedAt = performance.now();
    const clock = serverClock.current;
    dispatch({
      now: Date.now(),
      receivedAt,
      serverNow: clock ? clock.serverTime + receivedAt - clock.measuredAt : undefined,
      type: "workEvent",
      work,
    });
  }, []);

  useEffect(() => {
    const pending = pendingWork.current;
    let active = true;
    let request: AbortController | undefined;
    let timeout: number | undefined;
    const refresh = async () => {
      const controller = new AbortController();
      request = controller;
      timeout = window.setTimeout(() => controller.abort(), 3000);
      try {
        const measurement = await fetchParticipantWorkServerClock(controller.signal);
        if (active && measurement) serverClock.current = measurement;
      } catch {
        // Keep the last independent measurement across transient request failures.
      } finally {
        window.clearTimeout(timeout);
        if (active && awaitingInitialClock.current) {
          awaitingInitialClock.current = false;
          pending.forEach(applyWork);
          pending.clear();
        }
      }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 60_000);
    return () => {
      active = false;
      window.clearInterval(timer);
      window.clearTimeout(timeout);
      request?.abort();
    };
  }, [applyWork]);

  const handleRealtimeEvent = useCallback(
    (event: IMServerEvent) => {
      const snapshot = event?.type === "participant.work.snapshot" && Array.isArray(event.active_work);
      if (snapshot || (event?.type === "participant.work.updated" && event.work)) {
        if (snapshot) {
          pendingWork.current.clear();
          dispatch({ type: "reset" });
        }
        // Snapshots describe live leases without a transition reason.
        const updates = snapshot
          ? event.active_work!.map(
              (work): ParticipantWorkUpdate => ({
                ...work,
                reason: work.reason === "" ? "started" : work.reason,
              }),
            )
          : [event.work!];
        for (const work of updates) {
          [work.participant_id, work.user_id].forEach((value) => {
            const id = String(value || "").trim();
            if (id) {
              observedLeaseIdentitiesRef.current.add(id);
            }
          });
          const pending = pendingWork.current;
          const key = JSON.stringify([work.registry_epoch, work.participant_id, work.lease_id]);
          if (work.state === "idle" && (work.reason === "stopped" || work.reason === "stop_timed_out")) {
            const roomID = String(work.room_id || "").trim();
            const requestID = String(work.request_id || "").trim();
            const thread = String(work.thread_root_id || "").trim();
            const senderCandidates = [work.user_id, work.participant_id].flatMap((value) => {
              const raw = String(value || "").trim();
              if (!raw) return [];
              const canonical = String(resolveUserByLocalIdentity(raw, usersById)?.id || raw).trim();
              return canonical && canonical !== raw ? [raw, canonical] : [raw];
            });
            const keys = new Set<string>([String(work.lease_id || "").trim()]);
            senderCandidates.forEach((senderID) => {
              if (!roomID || !requestID) return;
              keys.add(requestStopKey(roomID, requestID, senderID, thread));
            });
            keys.delete("");
            setStopRequests((current) => {
              if (![...keys].some((stopKey) => current[stopKey])) return current;
              const next = { ...current };
              keys.forEach((stopKey) => delete next[stopKey]);
              return next;
            });
          }
          const previous = pending.get(key);
          if (awaitingInitialClock.current && (work.server_time_ms || previous)) {
            if (!previous || work.revision > previous.revision) {
              pending.delete(key);
              pending.set(key, work);
            }
          } else {
            applyWork(work);
          }
        }
        return;
      }
      if (event?.type === "message.created" && event.message) {
        const progress = parseTurnProgress(event.message);
        const requestID = turnRequestID(event.message);
        const roomID = String(event.room_id || "").trim();
        const thread = threadRootID(event.message);
        const senderID = String(event.message.sender_id || "").trim();
        const canonicalSenderID = String(resolveUserByLocalIdentity(senderID, usersById)?.id || senderID).trim();
        if (progress && requestID && roomID) {
          const keys = [requestStopKey(roomID, requestID, canonicalSenderID, thread)];
          setStopRequests((current) => {
            const matched = keys.filter((key) => current[key]);
            if (!matched.length) return current;
            // A terminal snapshot clears stop state for its own thread. A live
            // snapshot after a 404 means the turn is observable again and its
            // control may return; keep accepted/sending keys untouched.
            const removable = progressActive(progress)
              ? matched.filter((key) => current[key]?.state === "unavailable")
              : matched;
            if (!removable.length) return current;
            const next = { ...current };
            removable.forEach((key) => delete next[key]);
            return next;
          });
        }
      }
      if ((event?.type === "participant.updated" || event?.type === "participant.deleted") && event.participant) {
        const participantIDs = [
          event.participant.id,
          event.participant.channel_user_ref,
          event.participant.user_id,
        ].filter((value): value is string => Boolean(value));
        participantIDs.forEach((id) => observedLeaseIdentitiesRef.current.delete(id));
        // Profile/status updates may reset legacy detection, but do not end an
        // authoritative work lease or discard its stop control.
        if (event.type === "participant.deleted") {
          pendingWork.current.forEach((work, key) => {
            if (participantIDs.some((id) => localIdentitiesMatch(id, work.participant_id))) {
              pendingWork.current.delete(key);
            }
          });
          dispatch({ participantIDs, type: "participantLifecycle" });
        }
        return;
      }
      if (event?.type === "room.deleted") {
        const roomID = String(event.room_id || event.room?.id || "");
        pendingWork.current.forEach((work, key) => {
          if (work.room_id === roomID) pendingWork.current.delete(key);
        });
        setStopRequests((current) => {
          const prefix = requestStopPrefix(roomID);
          if (!Object.keys(current).some((key) => key.startsWith(prefix))) return current;
          return Object.fromEntries(Object.entries(current).filter(([key]) => !key.startsWith(prefix)));
        });
        dispatch({ roomID, type: "roomLifecycle" });
        return;
      }
      if (event?.type === "room.members_removed" && event.room?.id && Array.isArray(event.room.members)) {
        const { id: roomID, members } = event.room;
        pendingWork.current.forEach((work, key) => {
          if (work.room_id === roomID && !members.some((id) => localIdentitiesMatch(id, work.participant_id))) {
            pendingWork.current.delete(key);
          }
        });
        dispatch({ memberParticipantIDs: members, roomID, type: "roomLifecycle" });
      }
    },
    [applyWork, usersById],
  );

  const hasObservedWorkLease = useCallback((participantID: string | null | undefined): boolean => {
    const id = String(participantID || "").trim();
    return Boolean(id && observedLeaseIdentitiesRef.current.has(id));
  }, []);

  useEffect(() => {
    const activeLeaseIDs = new Set<string>();
    Object.values(state.activeByRoom).forEach((byParticipant) => {
      Object.values(byParticipant).forEach((byLease) => {
        Object.keys(byLease).forEach((leaseID) => activeLeaseIDs.add(leaseID));
      });
    });
    setStopRequests((current) => {
      const retained = Object.fromEntries(
        Object.entries(current).filter(([key]) => activeLeaseIDs.has(key) || key.startsWith(REQUEST_STOP_KEY_PREFIX)),
      );
      return Object.keys(retained).length === Object.keys(current).length ? current : retained;
    });
  }, [state.activeByRoom, stopRequests]);

  const stopWorkingTurn = useCallback(
    async (participant: ConversationWorkingParticipant, scope?: "all") => {
      const participantID = String(participant.participantID || "").trim();
      const leaseID = String(participant.leaseID || "").trim();
      const roomID = String(participant.roomID || "").trim();
      const requestID = String(participant.requestID || "").trim();
      if (!roomID || !requestID) {
        return;
      }
      const exactLease = Boolean(participantID && leaseID);
      const rawSenderID = String(participant.id || participant.participantID || "").trim();
      const senderID = String(resolveUserByLocalIdentity(rawSenderID, usersById)?.id || rawSenderID).trim();
      const thread = String(participant.threadRootID || "").trim();
      const key = exactLease ? leaseID : requestStopKey(roomID, requestID, senderID, thread);
      const fallbackKey = requestStopKey(roomID, requestID, senderID, thread);
      const requestStopByFallback = () =>
        stopParticipantWorkByRequestRequest({
          request_id: requestID,
          room_id: roomID,
          ...(senderID ? { sender_id: senderID } : {}),
          ...(participant.threadRootID ? { thread_root_id: participant.threadRootID } : {}),
        });
      const errorStatus = (error: unknown) =>
        error && typeof error === "object" && "status" in error ? (error as { status?: unknown }).status : undefined;
      setStopRequests((current) => ({ ...current, [key]: stopRequestWithTTL({ state: "sending" }) }));
      if (exactLease) {
        try {
          await stopParticipantWorkRequest(
            participantID,
            { lease_id: leaseID, request_id: requestID, room_id: roomID },
            scope,
          );
          // The lease can leave the client cache before the terminal message
          // update arrives. Carry the accepted state onto the request fallback
          // so it does not briefly rebuild a fresh stop button for the same turn.
          setStopRequests((current) => ({
            ...current,
            [key]: stopRequestWithTTL({ state: "accepted" }),
            [fallbackKey]: stopRequestWithTTL({ state: "accepted" }),
          }));
          return;
        } catch (error) {
          const status = errorStatus(error);
          if (status !== 404 && status !== 410) {
            setStopRequests((current) => ({
              ...current,
              [key]: stopRequestWithTTL({
                error: TURN_STOP_REQUEST_FAILED,
                state: "sending",
              }),
            }));
            return;
          }
          // The cached lease was swept, closed, or replaced on the server while
          // the turn kept running. Fall back to the request-scoped stop exactly
          // like a client that never received a lease.
        }
      }
      try {
        await requestStopByFallback();
        setStopRequests((current) =>
          exactLease
            ? {
                ...current,
                [key]: stopRequestWithTTL({ state: "accepted" }),
                [fallbackKey]: stopRequestWithTTL({ state: "accepted" }),
              }
            : { ...current, [key]: stopRequestWithTTL({ state: "accepted" }) },
        );
      } catch (error) {
        const status = errorStatus(error);
        if (status === 404) {
          // The server has neither a live lease nor persisted progress for this
          // turn. Hide the stale control instead of keeping a permanent 404.
          setStopRequests((current) => {
            const next = { ...current, [key]: { state: "unavailable" as const } };
            if (exactLease) next[fallbackKey] = { state: "unavailable" as const };
            return next;
          });
          return;
        }
        setStopRequests((current) => {
          const entry = stopRequestWithTTL({
            error: TURN_STOP_REQUEST_FAILED,
            state: "sending" as const,
          });
          const next = { ...current, [key]: entry };
          if (exactLease) next[fallbackKey] = stopRequestWithTTL(entry);
          return next;
        });
      }
    },
    [usersById],
  );

  const workingParticipantsForRoom = useCallback(
    (roomIDValue: string | null | undefined, messages?: readonly IMMessage[]): ConversationWorkingParticipant[] => {
      const roomID = String(roomIDValue || "").trim();
      if (!roomID) {
        return [];
      }
      const result: ConversationWorkingParticipant[] = [];
      Object.entries(activeParticipantWorkForRoom(state, roomID)).forEach(([participantID, byLease]) => {
        Object.values(byLease).forEach((lease) => {
          const user =
            resolveUserByLocalIdentity(lease.user_id, usersById) ??
            resolveUserByLocalIdentity(participantID, usersById);
          const agent = agents.find(
            (candidate) =>
              localIdentitiesMatch(candidate.id, participantID) ||
              localIdentitiesMatch(candidate.user_id, lease.user_id) ||
              (user ? agentMatchesUser(candidate, user) : false),
          );
          const id = String(user?.id || lease.user_id).trim();
          const name = String(agent?.name || user?.name || id).trim();
          if (!id || !name) {
            return;
          }
          const stopRequest = activeStopRequest(stopRequests[lease.lease_id]);
          const thinking = lease.status?.phase === "thinking" ? (lease.status.thinking?.text ?? "") : undefined;
          result.push({
            outputTokensPerSecond: lease.status?.output_tokens_per_second,
            outputRateExpiresAt: lease.outputRateExpiresAt,
            contextUsage: lease.status?.context_usage,
            contextUsageEpoch: lease.status?.context_usage_epoch,
            showContextUsage:
              agentRuntimeKind(agent) === "codex" ||
              agentRuntimeKind(agent) === "dsh" ||
              Boolean(lease.status?.context_usage),
            canStop: lease.capabilities?.includes("turn_stop_v1") === true && stopRequest?.state !== "unavailable",
            canSteer: lease.capabilities?.includes("turn_steer_v1") === true,
            id,
            leaseID: lease.lease_id,
            name,
            participantID: lease.participant_id,
            requestID: lease.request_id,
            threadRootID: lease.thread_root_id ?? undefined,
            roomID: lease.room_id,
            stopError: stopRequest?.error || lease.stop_error || undefined,
            stopSending: stopRequest?.state === "sending" && !stopRequest.error,
            stopping: Boolean(
              lease.stop_state === "stop_requested" ||
              (!lease.stop_state && (lease.stop_requested_at || stopRequest?.state === "accepted")),
            ),
            thinkingText: thinking,
            thinkingTruncated: lease.status?.thinking?.truncated === true,
            workStage: lease.status?.stage ?? undefined,
          });
        });
      });
      // A running turn whose lease never reached this browser still needs a
      // stop control; the server resolves the live lease from room + request,
      // or reconciles the persisted snapshot when the lease is already gone.
      if (messages?.length) {
        const fallbacks = turnStopFallbacks(roomID, messages);
        for (const fallback of fallbacks) {
          const fallbackThread = fallback.threadRootID || "";
          const emptyThreadFallback = fallbacks.some(
            (candidate) =>
              candidate.requestID === fallback.requestID &&
              localIdentitiesMatch(candidate.id, fallback.id) &&
              !(candidate.threadRootID || ""),
          );
          const otherThreadedFallback = fallbacks.some(
            (candidate) =>
              candidate !== fallback &&
              candidate.requestID === fallback.requestID &&
              localIdentitiesMatch(candidate.id, fallback.id) &&
              Boolean(candidate.threadRootID) &&
              candidate.threadRootID !== fallback.threadRootID,
          );
          const covered = result.some(
            (candidate) =>
              Boolean(candidate.leaseID) &&
              candidate.requestID === fallback.requestID &&
              localIdentitiesMatch(candidate.id, fallback.id) &&
              ((candidate.threadRootID || "") === fallbackThread ||
                // An autonomous Scion lease keeps the source event's empty
                // thread root while its progress message is delivered under the
                // server-derived Scion reply topic. Treat that single nonempty
                // thread as an alias only when no empty-thread fallback exists
                // and no other threaded turn competes for the same request.
                (!(candidate.threadRootID || "") &&
                  Boolean(fallbackThread) &&
                  !emptyThreadFallback &&
                  !otherThreadedFallback)),
          );
          if (covered) continue;
          const user = resolveUserByLocalIdentity(fallback.id, usersById);
          const agent = agents.find(
            (candidate) =>
              localIdentitiesMatch(candidate.id, fallback.id) ||
              localIdentitiesMatch(candidate.user_id, fallback.id) ||
              (user ? agentMatchesUser(candidate, user) : false),
          );
          const id = String(user?.id || fallback.id).trim();
          const name = String(agent?.name || user?.name || id).trim();
          if (!id || !name) continue;
          const exactStopKey = requestStopKey(roomID, fallback.requestID, id, fallback.threadRootID || "");
          let stopRequest = activeStopRequest(stopRequests[exactStopKey]);
          // A work lease may omit the server-derived Scion topic while the
          // persisted progress message carries it. Read the empty-thread alias
          // only when no distinct empty-thread turn owns it; never write or
          // clear across that alias.
          if (!stopRequest && fallback.threadRootID) {
            const emptyThreadTurn =
              result.some(
                (candidate) =>
                  candidate.requestID === fallback.requestID &&
                  localIdentitiesMatch(candidate.id, id) &&
                  !(candidate.threadRootID || ""),
              ) ||
              fallbacks.some(
                (candidate) =>
                  candidate.requestID === fallback.requestID &&
                  !candidate.threadRootID &&
                  localIdentitiesMatch(candidate.id, id),
              );
            if (!emptyThreadTurn) {
              stopRequest = activeStopRequest(stopRequests[requestStopKey(roomID, fallback.requestID, id, "")]);
            }
          }
          result.push({
            canStop: fallback.canStop && stopRequest?.state !== "unavailable",
            id,
            leaseID: "",
            name,
            participantID: "",
            requestID: fallback.requestID,
            threadRootID: fallback.threadRootID,
            roomID,
            stopError: stopRequest?.error || undefined,
            stopSending: stopRequest?.state === "sending" && !stopRequest.error,
            stopping: stopRequest?.state === "accepted",
          });
        }
      }
      return result.sort(
        (left, right) =>
          left.name.localeCompare(right.name) ||
          String(left.requestID || "").localeCompare(String(right.requestID || "")),
      );
    },
    [agents, state, stopRequests, usersById],
  );

  return { handleRealtimeEvent, hasObservedWorkLease, stopWorkingTurn, workingParticipantsForRoom };
}
