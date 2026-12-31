import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AgentLike } from "@/models/agents";
import type { IMMessage, IMServerEvent } from "@/models/conversations";
import { useParticipantWorkStatus } from "@/hooks/workspace/useParticipantWorkStatus";

const startedAt = Date.parse("2026-07-14T12:00:00Z");

function workEvent(overrides: Partial<NonNullable<IMServerEvent["work"]>> = {}): IMServerEvent {
  return {
    type: "participant.work.updated",
    work: {
      expires_at: "2026-07-14T12:00:15Z",
      kind: "agent_turn",
      lease_id: "lease-1",
      participant_id: "pt-worker",
      reason: "started",
      registry_epoch: "epoch-1",
      request_id: "message-1",
      revision: 1,
      room_id: "room-1",
      state: "working",
      user_id: "user-worker",
      ...overrides,
    },
  };
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("useParticipantWorkStatus", () => {
  it("replaces stale work and stop controls on authoritative snapshots", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({ agents: [], users: [{ id: "user-worker", name: "Worker" }] }),
    );
    await act(async () => {});
    act(() => result.current.handleRealtimeEvent(workEvent()));
    expect(result.current.workingParticipantsForRoom("room-1")).toHaveLength(1);
    act(() =>
      result.current.handleRealtimeEvent({
        type: "participant.work.snapshot",
        active_work: [{ ...workEvent({ lease_id: "other", room_id: "room-2" }).work!, reason: "" }],
      }),
    );
    expect(result.current.workingParticipantsForRoom("room-1")).toHaveLength(0);
    expect(result.current.workingParticipantsForRoom("room-2")[0]?.leaseID).toBe("other");
    act(() => result.current.handleRealtimeEvent({ type: "participant.work.snapshot", active_work: [] }));
    expect(result.current.workingParticipantsForRoom("room-2")).toHaveLength(0);
  });
  it("projects active lease state and expires it through one deadline timer", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({
        agents: [{ id: "agent-worker", name: "Agent Worker", user_id: "user-worker" } as AgentLike],
        users: [{ id: "user-worker", name: "Roster Worker" }],
      }),
    );

    await act(async () => {});
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);
    expect(result.current.hasObservedWorkLease("user-worker")).toBe(false);

    act(() =>
      result.current.handleRealtimeEvent(
        workEvent({
          capabilities: ["thinking_status_v1", "turn_stop_v1", "work_stage_v1"],
          reason: "status_updated",
          revision: 2,
          status: { phase: "thinking", sequence: 1, stage: "preparing_reply" },
        }),
      ),
    );
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([
      expect.objectContaining({
        id: "user-worker",
        leaseID: "lease-1",
        name: "Agent Worker",
        participantID: "pt-worker",
        requestID: "message-1",
        roomID: "room-1",
        workStage: "preparing_reply",
      }),
    ]);
    expect(result.current.hasObservedWorkLease("pt-worker")).toBe(true);
    expect(result.current.hasObservedWorkLease("user-worker")).toBe(true);
    expect(vi.getTimerCount()).toBe(2);

    act(() =>
      result.current.handleRealtimeEvent(
        workEvent({
          capabilities: ["turn_stop_v1"],
          reason: "stop_requested",
          revision: 3,
          stop_requested_at: "2026-07-14T12:00:01Z",
          stop_state: "stop_requested",
        }),
      ),
    );
    expect(result.current.workingParticipantsForRoom("room-1")[0]).toEqual(
      expect.objectContaining({ canStop: true, stopping: true }),
    );

    act(() =>
      result.current.handleRealtimeEvent(
        workEvent({
          capabilities: ["turn_stop_v1"],
          reason: "stop_failed",
          revision: 4,
          stop_error: "turn control is unavailable",
          stop_requested_at: "2026-07-14T12:00:01Z",
          stop_state: "stop_failed",
        }),
      ),
    );
    expect(result.current.workingParticipantsForRoom("room-1")[0]).toEqual(
      expect.objectContaining({
        canStop: true,
        stopError: "turn control is unavailable",
        stopping: false,
      }),
    );

    act(() => vi.advanceTimersByTime(15_000));
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);
    expect(vi.getTimerCount()).toBe(2);

    act(() =>
      result.current.handleRealtimeEvent({
        participant: { id: "pt-worker" },
        type: "participant.updated",
      }),
    );
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);
    expect(result.current.hasObservedWorkLease("pt-worker")).toBe(false);
  });

  it("uses the independent HTTP clock for work events delayed in transit", async () => {
    vi.useFakeTimers({ toFake: ["Date", "performance", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    vi.setSystemTime(startedAt - 5000);
    const fetchMock = vi.fn(
      async () => new Response("ok", { headers: { "X-CSGClaw-Server-Time-Ms": String(startedAt) } }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users: [] }));
    await act(async () => {});
    expect(fetchMock).toHaveBeenCalledWith("healthz", expect.objectContaining({ cache: "no-store" }));

    const status = {
      phase: "working",
      stage: "generating_reply",
      sequence: 1,
      output_tokens_per_second: 18,
      output_rate_sampled_at: startedAt,
    } as const;
    act(() => {
      vi.advanceTimersByTime(5800);
      result.current.handleRealtimeEvent(
        workEvent({
          server_time_ms: startedAt,
          expires_at: new Date(startedAt + 5000).toISOString(),
          status,
        }),
      );
    });
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);

    act(() =>
      result.current.handleRealtimeEvent(
        workEvent({
          lease_id: "fresh-lease",
          server_time_ms: startedAt + 5800,
          status: { ...status, output_rate_sampled_at: startedAt + 5800 },
        }),
      ),
    );
    expect(result.current.workingParticipantsForRoom("room-1")[0]?.outputRateExpiresAt).toBe(8300);
  });

  it("replays the latest working event after calibration and honors a newer idle event", async () => {
    vi.useFakeTimers({ toFake: ["Date", "performance", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    vi.setSystemTime(startedAt + 5000);
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            setTimeout(
              () =>
                resolve(
                  new Response("ok", {
                    headers: { "X-CSGClaw-Server-Time-Ms": String(startedAt + 400) },
                  }),
                ),
              800,
            );
          }),
      ),
    );
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users: [] }));

    const fresh = {
      server_time_ms: startedAt + 120,
      expires_at: new Date(startedAt + 5120).toISOString(),
      status: {
        phase: "working",
        stage: "generating_reply",
        sequence: 1,
        output_tokens_per_second: 18,
        output_rate_sampled_at: startedAt + 120,
      },
    } as const;
    act(() => {
      vi.advanceTimersByTime(120);
      result.current.handleRealtimeEvent(workEvent(fresh));
      result.current.handleRealtimeEvent(workEvent({ ...fresh, lease_id: "released-lease" }));
      result.current.handleRealtimeEvent(
        workEvent({
          lease_id: "released-lease",
          reason: "released",
          revision: 2,
          state: "idle",
        }),
      );
      result.current.handleRealtimeEvent(workEvent({ ...fresh, lease_id: "released-lease" }));
    });
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);

    await act(async () => vi.advanceTimersByTimeAsync(680));
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([
      expect.objectContaining({ leaseID: "lease-1", outputRateExpiresAt: 2620 }),
    ]);
  });

  it("falls back to the browser clock if the initial calibration times out", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    vi.stubGlobal(
      "fetch",
      vi.fn(
        (_url: string, options: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            options.signal?.addEventListener("abort", () => reject(options.signal?.reason), { once: true });
          }),
      ),
    );
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users: [] }));
    act(() => result.current.handleRealtimeEvent(workEvent({ server_time_ms: startedAt })));
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);

    await act(async () => vi.advanceTimersByTimeAsync(3000));
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([
      expect.objectContaining({ leaseID: "lease-1" }),
    ]);
  });

  it("does not display idle work updates", () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({
        agents: [],
        users: [{ id: "user-worker", name: "Worker" }],
      }),
    );

    act(() => result.current.handleRealtimeEvent(workEvent({ reason: "released", revision: 2, state: "idle" })));
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);
  });

  it.each([undefined, "all"] as const)("posts an exact lease stop with scope %s", async (scope) => {
    const fetchMock = vi.fn(
      async () =>
        new Response(
          JSON.stringify({
            accepted: true,
            lease_id: "lease-2",
            participant_id: "pt-worker",
            registry_epoch: "epoch-1",
            request_id: "message-2",
            requested_at: "2026-07-20T03:00:08Z",
            room_id: "room-1",
            state: "stop_requested",
          }),
          { status: 202 },
        ),
    );
    vi.stubGlobal("fetch", fetchMock);
    const { result } = renderHook(() => useParticipantWorkStatus({ agents: [], users: [] }));

    await act(async () => {
      await result.current.stopWorkingTurn(
        {
          id: "user-worker",
          leaseID: "lease-2",
          name: "Worker",
          participantID: "pt-worker",
          requestID: "message-2",
          roomID: "room-1",
        },
        scope,
      );
    });

    expect(fetchMock).toHaveBeenCalledWith(
      "api/v1/channels/csgclaw/participants/pt-worker/work:stop" + (scope ? "?stop_all=true" : ""),
      expect.objectContaining({
        body: JSON.stringify({
          lease_id: "lease-2",
          request_id: "message-2",
          room_id: "room-1",
        }),
        method: "POST",
      }),
    );
  });
  it("allows retry after an accepted stop times out on the server", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("{}", { status: 202 })));
    const { result } = renderHook(() =>
      useParticipantWorkStatus({ agents: [], users: [{ id: "user-worker", name: "Worker" }] }),
    );
    act(() => result.current.handleRealtimeEvent(workEvent({ capabilities: ["turn_stop_v1"] })));
    await act(async () => result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room-1")[0]));
    expect(result.current.workingParticipantsForRoom("room-1")[0].stopping).toBe(true);
    act(() =>
      result.current.handleRealtimeEvent(
        workEvent({
          capabilities: ["turn_stop_v1"],
          revision: 3,
          reason: "stop_timed_out",
          stop_state: "stop_timed_out",
          stop_error: "No confirmation",
          stop_requested_at: "2026-07-14T12:00:01Z",
        }),
      ),
    );
    expect(result.current.workingParticipantsForRoom("room-1")[0]).toMatchObject({
      canStop: true,
      stopping: false,
      stopError: "No confirmation",
    });
  });

  it("keeps an active turn stoppable across ordinary participant updates", () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({ agents: [], users: [{ id: "user-worker", name: "Worker" }] }),
    );
    act(() => result.current.handleRealtimeEvent(workEvent({ capabilities: ["turn_stop_v1"] })));
    act(() =>
      result.current.handleRealtimeEvent({
        type: "participant.updated",
        participant: { id: "pt-worker", user_id: "user-worker", metadata: { display_name: "Updated Worker" } },
      }),
    );
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([
      expect.objectContaining({ canStop: true, leaseID: "lease-1", requestID: "message-1" }),
    ]);
  });

  it("removes an active turn when its participant is deleted", () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({ agents: [], users: [{ id: "user-worker", name: "Worker" }] }),
    );
    act(() => result.current.handleRealtimeEvent(workEvent({ capabilities: ["turn_stop_v1"] })));
    act(() =>
      result.current.handleRealtimeEvent({
        type: "participant.deleted",
        participant: { id: "pt-worker", user_id: "user-worker" },
      }),
    );
    expect(result.current.workingParticipantsForRoom("room-1")).toEqual([]);
    expect(result.current.hasObservedWorkLease("pt-worker")).toBe(false);
  });

  it("advertises steer only for a lease that carries the capability", () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({ agents: [], users: [{ id: "user-worker", name: "Worker" }] }),
    );

    act(() => result.current.handleRealtimeEvent(workEvent({ capabilities: ["turn_stop_v1"] })));
    expect(result.current.workingParticipantsForRoom("room-1")[0]).toEqual(
      expect.objectContaining({ canSteer: false }),
    );

    act(() =>
      result.current.handleRealtimeEvent(
        workEvent({
          capabilities: ["turn_stop_v1", "turn_steer_v1"],
          reason: "status_updated",
          revision: 2,
        }),
      ),
    );
    expect(result.current.workingParticipantsForRoom("room-1")[0]).toEqual(expect.objectContaining({ canSteer: true }));
  });

  const runningMessages: IMMessage[] = [
    {
      id: "turn-1",
      sender_id: "user-worker",
      content: "",
      metadata: {
        codex: { request_id: "message-9" },
        csgclaw: {
          turn_progress: {
            id: "turn",
            status: "running",
            revision: 1,
            started_at: "2026-07-14T12:00:00Z",
            capabilities: ["turn_stop_v1"],
            items: [],
          },
        },
      },
    },
  ];

  it("keeps a stop target for a running message whose lease never arrived", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    const fetchMock = vi.fn(
      async () =>
        new Response(
          JSON.stringify({
            accepted: true,
            lease_id: "lease-9",
            participant_id: "pt-worker",
            registry_epoch: "epoch-1",
            request_id: "message-9",
            requested_at: "2026-07-20T03:00:08Z",
            room_id: "room-1",
            state: "stop_requested",
          }),
          { status: 202 },
        ),
    );
    vi.stubGlobal("fetch", fetchMock);
    const { result } = renderHook(() =>
      useParticipantWorkStatus({
        agents: [{ id: "agent-worker", name: "Agent Worker", user_id: "user-worker" } as AgentLike],
        users: [{ id: "user-worker", name: "Roster Worker" }],
      }),
    );
    await act(async () => {});
    expect(result.current.workingParticipantsForRoom("room-1", runningMessages)).toEqual([
      expect.objectContaining({
        canStop: true,
        id: "user-worker",
        leaseID: "",
        name: "Agent Worker",
        participantID: "",
        requestID: "message-9",
        roomID: "room-1",
      }),
    ]);

    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room-1", runningMessages)[0]);
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "api/v1/channels/csgclaw/work:stop",
      expect.objectContaining({
        body: JSON.stringify({ request_id: "message-9", room_id: "room-1", sender_id: "user-worker" }),
        method: "POST",
      }),
    );
    expect(result.current.workingParticipantsForRoom("room-1", runningMessages)[0]).toEqual(
      expect.objectContaining({ canStop: true, stopping: true }),
    );
  });

  it("hides a stale fallback instead of retaining a permanent 404", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(startedAt);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response("active work lease not found", { status: 404 })),
    );
    const { result } = renderHook(() =>
      useParticipantWorkStatus({ agents: [], users: [{ id: "user-worker", name: "Worker" }] }),
    );
    await act(async () => {});
    await act(async () => {
      await result.current.stopWorkingTurn(result.current.workingParticipantsForRoom("room-1", runningMessages)[0]);
    });
    const participant = result.current.workingParticipantsForRoom("room-1", runningMessages)[0];
    expect(participant).toEqual(expect.objectContaining({ canStop: false, stopSending: false, stopping: false }));
    expect(participant.stopError).toBeUndefined();
  });
});
