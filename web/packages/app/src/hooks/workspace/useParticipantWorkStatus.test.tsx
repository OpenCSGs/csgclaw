import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { IMMessage, IMServerEvent, IMUser, ParticipantWorkUpdate } from "@/models/conversations";
import {
  fetchParticipantWorkServerClock,
  stopParticipantWorkByRequestRequest,
  stopParticipantWorkRequest,
} from "@/api/im";
import { useParticipantWorkStatus } from "./useParticipantWorkStatus";

vi.mock("@/api/im", () => ({
  fetchParticipantWorkServerClock: vi.fn(),
  stopParticipantWorkByRequestRequest: vi.fn(),
  stopParticipantWorkRequest: vi.fn(),
}));

const mockedClock = vi.mocked(fetchParticipantWorkServerClock);
const mockedStopByRequest = vi.mocked(stopParticipantWorkByRequestRequest);
const mockedStop = vi.mocked(stopParticipantWorkRequest);

const users: IMUser[] = [{ id: "user-worker", name: "Worker" }];

function runningMessage(
  id: string,
  requestID: string,
  threadRootID?: string,
  options: { capabilities?: string[]; senderID?: string } = {},
): IMMessage {
  return {
    id,
    sender_id: options.senderID ?? "user-worker",
    content: "Working",
    metadata: {
      csgclaw: {
        request_id: requestID,
        turn_progress: {
          id: `turn-${requestID}`,
          status: "running",
          revision: 1,
          started_at: "2026-12-29T00:00:00Z",
          capabilities: options.capabilities ?? ["turn_stop_v1"],
          items: [],
        },
      },
    },
    ...(threadRootID ? { relates_to: { rel_type: "m.thread", event_id: threadRootID } } : {}),
  };
}

function finishedMessage(message: IMMessage): IMMessage {
  return {
    ...message,
    metadata: {
      csgclaw: {
        request_id: message.metadata?.csgclaw && (message.metadata.csgclaw as { request_id?: string }).request_id,
        turn_progress: {
          id: "turn",
          status: "interrupted",
          revision: 2,
          started_at: "2026-12-29T00:00:00Z",
          items: [],
        },
      },
    },
  };
}

describe("useParticipantWorkStatus fallback", () => {
  beforeEach(() => {
    mockedClock.mockReset();
    mockedClock.mockResolvedValue({
      measuredAt: performance.now(),
      serverTime: Date.now(),
    } as Awaited<ReturnType<typeof fetchParticipantWorkServerClock>>);
    mockedStopByRequest.mockReset();
    mockedStop.mockReset();
  });

  it("stops a lease-less thread turn by request and clears accepted state on terminal progress", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const message = runningMessage("turn-message", "request-thread", "thread-root");
    let participants = result.current.workingParticipantsForRoom("room", [message]);
    expect(participants).toEqual([
      expect.objectContaining({
        id: "user-worker",
        leaseID: "",
        requestID: "request-thread",
        threadRootID: "thread-root",
      }),
    ]);

    await act(async () => {
      await result.current.stopWorkingTurn(participants[0]);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-thread",
      room_id: "room",
      sender_id: "user-worker",
      thread_root_id: "thread-root",
    });
    participants = result.current.workingParticipantsForRoom("room", [message]);
    expect(participants[0].stopping).toBe(true);

    act(() => {
      const terminal: IMServerEvent = {
        type: "message.created",
        room_id: "room",
        message: finishedMessage(message),
      };
      result.current.handleRealtimeEvent(terminal);
    });
    participants = result.current.workingParticipantsForRoom("room", [message]);
    expect(participants[0].stopping).toBe(false);
  });

  it("does not rebuild an enabled stop button when an accepted lease expires before the terminal progress", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-stop",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-stop",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockResolvedValue({ accepted: true } as never);
    const message = runningMessage("stop-message", "request-stop");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])).toEqual([
        expect.objectContaining({ leaseID: "lease-stop", requestID: "request-stop" }),
      ]),
    );
    const leaseParticipant = result.current.workingParticipantsForRoom("room", [message])[0];
    await act(async () => {
      await result.current.stopWorkingTurn(leaseParticipant);
    });
    expect(mockedStop).toHaveBeenCalled();

    act(() =>
      result.current.handleRealtimeEvent({
        type: "participant.work.updated",
        work: { ...lease, reason: "released", revision: 2, state: "idle", server_time_ms: Date.now() },
      }),
    );
    await waitFor(() => {
      const participants = result.current.workingParticipantsForRoom("room", [message]);
      expect(participants).toHaveLength(1);
      expect(participants[0]).toEqual(
        expect.objectContaining({ leaseID: "", requestID: "request-stop", stopping: true }),
      );
    });
  });

  it("keeps a stale fallback visible alongside a different live lease and skips a covered request", async () => {
    const now = Date.now();
    const liveLease: IMServerEvent = {
      type: "participant.work.snapshot",
      active_work: [
        {
          capabilities: ["turn_stop_v1"],
          expires_at: new Date(now + 60_000).toISOString(),
          kind: "agent_turn",
          lease_id: "lease-live",
          participant_id: "pt-worker",
          reason: "",
          registry_epoch: "epoch",
          request_id: "request-live",
          revision: 1,
          room_id: "room",
          server_time_ms: now,
          state: "working",
          user_id: "user-worker",
        },
      ],
    };
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent(liveLease));
    await waitFor(() =>
      expect(
        result.current.workingParticipantsForRoom("room", [runningMessage("live-message", "request-live")]),
      ).toHaveLength(1),
    );
    const covered = result.current.workingParticipantsForRoom("room", [runningMessage("live-message", "request-live")]);
    expect(covered[0].leaseID).toBe("lease-live");

    const withStale = result.current.workingParticipantsForRoom("room", [
      runningMessage("live-message", "request-live"),
      runningMessage("stale-message", "request-stale"),
    ]);
    expect(withStale.map((participant) => participant.requestID).sort()).toEqual(["request-live", "request-stale"]);
    expect(withStale.find((participant) => participant.requestID === "request-stale")?.leaseID).toBe("");
  });

  it("hides the fallback stop control when progress did not advertise turn_stop_v1", async () => {
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const participants = result.current.workingParticipantsForRoom("room", [
      runningMessage("no-stop", "request-no-stop", undefined, { capabilities: [] }),
    ]);
    expect(participants).toHaveLength(1);
    expect(participants[0]).toEqual(expect.objectContaining({ canStop: false, leaseID: "" }));
  });

  it("keeps two agents on one source request independent and sends the target sender", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const secondUser: IMUser = { id: "user-manager", name: "Manager" };
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users: [...users, secondUser] }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const messages = [
      runningMessage("worker-turn", "request-shared"),
      runningMessage("manager-turn", "request-shared", undefined, { senderID: "user-manager" }),
    ];
    const participants = result.current.workingParticipantsForRoom("room", messages);
    expect(participants.map((participant) => participant.id).sort()).toEqual(["user-manager", "user-worker"]);
    const manager = participants.find((participant) => participant.id === "user-manager");
    expect(manager).toBeDefined();
    await act(async () => {
      await result.current.stopWorkingTurn(manager!);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-shared",
      room_id: "room",
      sender_id: "user-manager",
    });
    const afterStop = result.current.workingParticipantsForRoom("room", messages);
    expect(afterStop.find((participant) => participant.id === "user-manager")?.stopping).toBe(true);
    expect(afterStop.find((participant) => participant.id === "user-worker")?.stopping).toBe(false);
  });

  it("hides a stale fallback after the server answers 404 instead of retaining a permanent error", async () => {
    mockedStopByRequest.mockRejectedValue({ status: 404, message: "lease not found" });
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const message = runningMessage("stale", "request-stale");
    const participants = result.current.workingParticipantsForRoom("room", [message]);
    await act(async () => {
      await result.current.stopWorkingTurn(participants[0]);
    });
    const after = result.current.workingParticipantsForRoom("room", [message]);
    expect(after[0]).toEqual(expect.objectContaining({ canStop: false, stopError: undefined, stopping: false }));
  });

  it("falls back to request stop when a cached lease was already swept on the server", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-stale",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-fallback",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockRejectedValue({ status: 404, message: "active work lease not found" });
    mockedStopByRequest.mockResolvedValue(undefined);
    const message = runningMessage("fallback-message", "request-fallback");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])[0]?.leaseID).toBe("lease-stale"),
    );
    const leaseParticipant = result.current.workingParticipantsForRoom("room", [message])[0];
    await act(async () => {
      await result.current.stopWorkingTurn(leaseParticipant);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-fallback",
      room_id: "room",
      sender_id: "user-worker",
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);

    act(() =>
      result.current.handleRealtimeEvent({
        type: "participant.work.updated",
        work: { ...lease, reason: "released", revision: 2, state: "idle", server_time_ms: Date.now() },
      }),
    );
    await waitFor(() => {
      const participants = result.current.workingParticipantsForRoom("room", [message]);
      expect(participants).toHaveLength(1);
      expect(participants[0]).toEqual(expect.objectContaining({ leaseID: "", stopping: true }));
    });
  });

  it("hides both cached lease and fallback controls when request stop also answers 404", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-gone",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-gone",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockRejectedValue({ status: 404, message: "active work lease not found" });
    mockedStopByRequest.mockRejectedValue({ status: 404, message: "active work lease not found" });
    const message = runningMessage("gone-message", "request-gone");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])[0]?.leaseID).toBe("lease-gone"),
    );
    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room", [message])[0]);
    });
    expect(mockedStopByRequest).toHaveBeenCalledTimes(1);
    const after = result.current.workingParticipantsForRoom("room", [message]);
    expect(after[0]).toEqual(expect.objectContaining({ canStop: false, leaseID: "lease-gone", stopError: undefined }));
  });

  it("falls back to request stop when the cached lease answers 410 Gone", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-closed",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-closed",
      revision: 2,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockRejectedValue({ status: 410, message: "work lease is closed" });
    mockedStopByRequest.mockResolvedValue(undefined);
    const message = runningMessage("closed-message", "request-closed");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])[0]?.leaseID).toBe("lease-closed"),
    );
    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room", [message])[0]);
    });
    expect(mockedStopByRequest).toHaveBeenCalledTimes(1);
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);
  });

  it("keeps lease stop errors that are not 404/410 without calling the request fallback", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-error",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-error",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockRejectedValue({ status: 500, message: "turn stop failed" });
    const message = runningMessage("error-message", "request-error");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])[0]?.leaseID).toBe("lease-error"),
    );
    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room", [message])[0]);
    });
    expect(mockedStopByRequest).not.toHaveBeenCalled();
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopError).toBe("turn_stop_request_failed");
  });

  it("keeps an exact-lease stop error through the expiry sweep and drops it after the TTL", async () => {
    vi.useFakeTimers();
    try {
      const now = Date.now();
      const lease: ParticipantWorkUpdate = {
        capabilities: ["turn_stop_v1"],
        expires_at: new Date(now + 60_000).toISOString(),
        kind: "agent_turn",
        lease_id: "lease-error-ttl",
        participant_id: "pt-worker",
        reason: "started",
        registry_epoch: "epoch",
        request_id: "request-error-ttl",
        revision: 1,
        room_id: "room",
        server_time_ms: now,
        state: "working",
        user_id: "user-worker",
      };
      mockedStop.mockRejectedValue({ status: 500, message: "turn stop failed" });
      const message = runningMessage("error-ttl-message", "request-error-ttl");
      const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
      await act(async () => {
        await Promise.resolve();
      });
      act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
      await act(async () => {
        await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room", [message])[0]);
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0].stopError).toBe(
        "turn_stop_request_failed",
      );
      await act(async () => {
        vi.advanceTimersByTime(1);
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0].stopError).toBe(
        "turn_stop_request_failed",
      );
      await act(async () => {
        vi.advanceTimersByTime(30_000);
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0].stopError).toBeUndefined();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps an accepted exact-lease stop state through the expiry sweep", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-accepted-ttl",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-accepted-ttl",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockResolvedValue({ accepted: true } as never);
    const message = runningMessage("accepted-ttl-message", "request-accepted-ttl");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])[0]?.leaseID).toBe("lease-accepted-ttl"),
    );
    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room", [message])[0]);
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 25));
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0]).toEqual(
      expect.objectContaining({ leaseID: "lease-accepted-ttl", stopping: true }),
    );
  });

  it("stores the stable failure code when request fallback stop fails", async () => {
    mockedStopByRequest.mockRejectedValue({ status: 500, message: "turn stop failed" });
    const message = runningMessage("fallback-error-message", "request-fallback-error");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const participant = result.current.workingParticipantsForRoom("room", [message])[0];
    await act(async () => {
      await result.current.stopWorkingTurn(participant);
    });
    expect(mockedStop).not.toHaveBeenCalled();
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopError).toBe("turn_stop_request_failed");
  });

  it("resolves a stale fallback sender alias when users load before the stop click", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const { result, rerender } = renderHook(
      ({ hookUsers }: { hookUsers: IMUser[] }) => useParticipantWorkStatus({ agents: [], users: hookUsers }),
      { initialProps: { hookUsers: [] as IMUser[] } },
    );
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const message = runningMessage("stale-alias-message", "request-stale-alias", undefined, { senderID: "worker" });
    const stale = result.current.workingParticipantsForRoom("room", [message]);
    expect(stale).toEqual([expect.objectContaining({ id: "worker", leaseID: "" })]);
    rerender({ hookUsers: users });
    await act(async () => {
      await result.current.stopWorkingTurn(stale[0]);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-stale-alias",
      room_id: "room",
      sender_id: "user-worker",
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);
  });

  it("clears request fallback state for legacy sender aliases using the resolved canonical id", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const message = runningMessage("alias-message", "request-alias", undefined, { senderID: "worker" });
    const participants = result.current.workingParticipantsForRoom("room", [message]);
    expect(participants).toEqual([expect.objectContaining({ id: "user-worker", leaseID: "" })]);
    await act(async () => {
      await result.current.stopWorkingTurn(participants[0]);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-alias",
      room_id: "room",
      sender_id: "user-worker",
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);
    act(() => {
      result.current.handleRealtimeEvent({
        type: "message.created",
        room_id: "room",
        message: finishedMessage(message),
      });
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(false);
  });

  it("isolates request fallback stop state by thread root for the same request", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const messageA = runningMessage("thread-a-message", "request-thread-isolation", "thread-a");
    const messageB = runningMessage("thread-b-message", "request-thread-isolation", "thread-b");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const before = result.current.workingParticipantsForRoom("room", [messageA, messageB]);
    expect(before).toHaveLength(2);
    const threadA = before.find((participant) => participant.threadRootID === "thread-a");
    expect(threadA).toBeTruthy();
    await act(async () => {
      await result.current.stopWorkingTurn(threadA!);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-thread-isolation",
      room_id: "room",
      sender_id: "user-worker",
      thread_root_id: "thread-a",
    });
    const after = result.current.workingParticipantsForRoom("room", [messageA, messageB]);
    expect(after.find((participant) => participant.threadRootID === "thread-a")?.stopping).toBe(true);
    expect(after.find((participant) => participant.threadRootID === "thread-b")?.stopping).toBe(false);

    act(() => {
      result.current.handleRealtimeEvent({
        type: "message.created",
        room_id: "room",
        message: finishedMessage(messageA),
      });
    });
    const afterTerminal = result.current.workingParticipantsForRoom("room", [messageA, messageB]);
    expect(afterTerminal.find((participant) => participant.threadRootID === "thread-b")?.stopping).toBe(false);
  });

  it("clears accepted stop state when a retired lease reports stop_timed_out", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-retire-stop",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-retire-stop",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    mockedStop.mockResolvedValue({ accepted: true } as never);
    const message = runningMessage("retire-stop-message", "request-retire-stop");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() =>
      expect(result.current.workingParticipantsForRoom("room", [message])[0]?.leaseID).toBe("lease-retire-stop"),
    );
    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room", [message])[0]);
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);
    act(() => {
      result.current.handleRealtimeEvent({
        type: "participant.work.updated",
        work: {
          ...lease,
          reason: "stop_timed_out",
          revision: 2,
          state: "idle",
          stop_state: "stop_timed_out",
          stop_error: "runtime did not confirm turn stop before the lease was retired",
          server_time_ms: Date.now(),
        },
      });
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0]).toEqual(
      expect.objectContaining({ canStop: true, leaseID: "", stopping: false }),
    );
    act(() => {
      result.current.handleRealtimeEvent({
        type: "message.created",
        room_id: "room",
        message: finishedMessage(message),
      });
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0]?.stopping).toBe(false);
    expect(result.current.workingParticipantsForRoom("room", [finishedMessage(message)])).toHaveLength(0);
  });

  it("keeps empty-thread fallback state isolated from another thread turn with the same request", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const empty = runningMessage("empty-thread-message", "request-shared");
    const threaded = runningMessage("threaded-message", "request-shared", "thread-a");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const before = result.current.workingParticipantsForRoom("room", [empty, threaded]);
    expect(before).toHaveLength(2);
    const emptyRow = before.find((participant) => !participant.threadRootID);
    expect(emptyRow).toBeTruthy();
    await act(async () => {
      await result.current.stopWorkingTurn(emptyRow!);
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-shared",
      room_id: "room",
      sender_id: "user-worker",
    });
    const after = result.current.workingParticipantsForRoom("room", [empty, threaded]);
    expect(after.find((participant) => !participant.threadRootID)?.stopping).toBe(true);
    expect(after.find((participant) => participant.threadRootID === "thread-a")?.stopping).toBe(false);

    act(() => {
      result.current.handleRealtimeEvent({
        type: "message.created",
        room_id: "room",
        message: finishedMessage(threaded),
      });
    });
    expect(
      result.current
        .workingParticipantsForRoom("room", [empty, threaded])
        .find((participant) => !participant.threadRootID)?.stopping,
    ).toBe(true);
  });

  it("covers a Scion topic fallback with its empty-thread lease without swallowing a real empty turn", async () => {
    const now = Date.now();
    const lease: ParticipantWorkUpdate = {
      capabilities: ["turn_stop_v1"],
      expires_at: new Date(now + 60_000).toISOString(),
      kind: "agent_turn",
      lease_id: "lease-alias",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch",
      request_id: "request-alias",
      revision: 1,
      room_id: "room",
      server_time_ms: now,
      state: "working",
      user_id: "user-worker",
    };
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [lease] }));
    await waitFor(() => expect(result.current.workingParticipantsForRoom("room", [])[0]?.leaseID).toBe("lease-alias"));
    const topicProgress = runningMessage("alias-progress", "request-alias", "scion-topic-1");
    const aliased = result.current.workingParticipantsForRoom("room", [topicProgress]);
    expect(aliased).toHaveLength(1);
    expect(aliased[0]).toEqual(expect.objectContaining({ leaseID: "lease-alias", threadRootID: undefined }));

    const emptyProgress = runningMessage("empty-progress", "request-alias");
    const split = result.current.workingParticipantsForRoom("room", [emptyProgress, topicProgress]);
    expect(split).toHaveLength(2);
    expect(split.find((participant) => participant.leaseID === "lease-alias")?.threadRootID).toBeUndefined();
    expect(
      split.find((participant) => participant.leaseID === "" && participant.threadRootID === "scion-topic-1"),
    ).toBeTruthy();
  });

  it("stops a lease-less fallback row when invoked with Stop all scope", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const message = runningMessage("stop-all-fallback", "request-stop-all");
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
    await waitFor(() => expect(mockedClock).toHaveBeenCalled());
    const participant = result.current.workingParticipantsForRoom("room", [message])[0];
    expect(participant.leaseID).toBe("");
    await act(async () => {
      await result.current.stopWorkingTurn(participant, "all");
    });
    expect(mockedStopByRequest).toHaveBeenCalledWith({
      request_id: "request-stop-all",
      room_id: "room",
      sender_id: "user-worker",
    });
    expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);
  });

  it("expires a hanging request stop sending state after its TTL", async () => {
    mockedStopByRequest.mockReturnValue(new Promise(() => {}) as never);
    const message = runningMessage("ttl-sending-message", "request-ttl-sending");
    vi.useFakeTimers();
    try {
      const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
      const participant = result.current.workingParticipantsForRoom("room", [message])[0];
      await act(async () => {
        void result.current.stopWorkingTurn(participant);
        await Promise.resolve();
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0]).toEqual(
        expect.objectContaining({ canStop: true, stopSending: true }),
      );
      await act(async () => {
        vi.advanceTimersByTime(30_001);
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0]).toEqual(
        expect.objectContaining({ canStop: true, stopSending: false, stopping: false }),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("expires a request fallback stop state after its TTL when terminal progress never arrives", async () => {
    mockedStopByRequest.mockResolvedValue(undefined);
    const message = runningMessage("ttl-message", "request-ttl");
    vi.useFakeTimers();
    try {
      const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users }));
      const participant = result.current.workingParticipantsForRoom("room", [message])[0];
      await act(async () => {
        await result.current.stopWorkingTurn(participant);
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0].stopping).toBe(true);
      await act(async () => {
        vi.advanceTimersByTime(30_001);
      });
      expect(result.current.workingParticipantsForRoom("room", [message])[0]).toEqual(
        expect.objectContaining({ canStop: true, stopping: false }),
      );
    } finally {
      vi.useRealTimers();
    }
  });
});
