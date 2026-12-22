import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { errorMessage } from "@/api/client";
import { fetchParticipantWorkServerClock, stopParticipantWorkRequest } from "@/api/im";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane";
import { agentRuntimeKind, type AgentLike } from "@/models/agents";
import {
  agentMatchesUser,
  buildUsersById,
  localIdentitiesMatch,
  resolveUserByLocalIdentity,
} from "@/models/conversations";
import type { IMServerEvent, IMUser, ParticipantWorkUpdate } from "@/models/conversations";
import {
  activeParticipantWorkForRoom,
  createParticipantWorkState,
  nextParticipantWorkDeadline,
  participantWorkReducer,
} from "./participantWorkState";

type UseParticipantWorkStatusArgs = {
  agents: readonly AgentLike[];
  users: readonly IMUser[];
};

export type ParticipantWorkStatus = {
  handleRealtimeEvent: (event: IMServerEvent) => void;
  hasObservedWorkLease: (participantID: string | null | undefined) => boolean;
  stopWorkingTurn: (participant: ConversationWorkingParticipant, scope?: "all") => Promise<void>;
  workingParticipantsForRoom: (roomID: string | null | undefined) => ConversationWorkingParticipant[];
};

export function useParticipantWorkStatus({ agents, users }: UseParticipantWorkStatusArgs): ParticipantWorkStatus {
  const [state, dispatch] = useReducer(participantWorkReducer, undefined, createParticipantWorkState);
  const [stopRequests, setStopRequests] = useState<Record<string, { error?: string; state: "sending" | "accepted" }>>(
    {},
  );
  const serverClock = useRef<Awaited<ReturnType<typeof fetchParticipantWorkServerClock>>>(undefined);
  const awaitingInitialClock = useRef(true);
  const pendingWork = useRef(new Map<string, ParticipantWorkUpdate>());
  const observedLeaseIdentitiesRef = useRef(new Set<string>());
  const usersById = useMemo(() => buildUsersById(users), [users]);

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
    [applyWork],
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
      const retained = Object.fromEntries(Object.entries(current).filter(([leaseID]) => activeLeaseIDs.has(leaseID)));
      return Object.keys(retained).length === Object.keys(current).length ? current : retained;
    });
  }, [state.activeByRoom, stopRequests]);

  const stopWorkingTurn = useCallback(async (participant: ConversationWorkingParticipant, scope?: "all") => {
    const participantID = String(participant.participantID || "").trim();
    const leaseID = String(participant.leaseID || "").trim();
    const roomID = String(participant.roomID || "").trim();
    const requestID = String(participant.requestID || "").trim();
    if (!participantID || !leaseID || !roomID || !requestID) {
      return;
    }
    setStopRequests((current) => ({ ...current, [leaseID]: { state: "sending" } }));
    try {
      await stopParticipantWorkRequest(
        participantID,
        { lease_id: leaseID, request_id: requestID, room_id: roomID },
        scope,
      );
      setStopRequests((current) => ({ ...current, [leaseID]: { state: "accepted" } }));
    } catch (error) {
      setStopRequests((current) => ({
        ...current,
        [leaseID]: {
          error: errorMessage(error, "Failed to request turn stop"),
          state: "sending",
        },
      }));
    }
  }, []);

  const workingParticipantsForRoom = useCallback(
    (roomIDValue: string | null | undefined): ConversationWorkingParticipant[] => {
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
          const stopRequest = stopRequests[lease.lease_id];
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
            canStop: lease.capabilities?.includes("turn_stop_v1") === true,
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
