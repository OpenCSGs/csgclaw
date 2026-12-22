import { describe, expect, it } from "vitest";
import { resolveSteerTarget, steerCandidates, type SteerCandidate } from "./steerTarget";

const manager: SteerCandidate = {
  id: "u-manager",
  participantID: "pt-manager",
  leaseID: "lease-manager",
  canSteer: true,
  roomID: "room-1",
};
const worker: SteerCandidate = {
  id: "u-worker",
  participantID: "pt-worker",
  leaseID: "lease-worker",
  canSteer: true,
  roomID: "room-1",
};
const secondWorker: SteerCandidate = {
  id: "u-worker-2",
  participantID: "pt-worker-2",
  leaseID: "lease-worker-2",
  canSteer: true,
  roomID: "room-1",
};

describe("steerCandidates", () => {
  it("keeps room-level live participants in this room", () => {
    const threadTurn: SteerCandidate = { ...worker, participantID: "pt-thread", threadRootID: "root-1" };
    const otherRoom: SteerCandidate = { ...worker, participantID: "pt-other", roomID: "room-2" };
    const idle: SteerCandidate = { id: "u-idle" };
    expect(steerCandidates([manager, worker, threadTurn, otherRoom, idle], "room-1")).toEqual([
      manager,
      worker,
    ]);
  });

  it("drops a working row that has no lease, because the server refuses it", () => {
    const unleased: SteerCandidate = { ...worker, leaseID: "  " };
    expect(steerCandidates([manager, unleased], "room-1")).toEqual([manager]);
  });

  it("drops a turn whose runtime does not accept mid-turn guidance", () => {
    const dshTurn: SteerCandidate = { ...worker, canSteer: false };
    const unknownRuntime: SteerCandidate = { ...secondWorker, canSteer: undefined };
    expect(steerCandidates([manager, dshTurn, unknownRuntime], "room-1")).toEqual([manager]);
  });

  it("accepts rows that predate the room field", () => {
    const legacy: SteerCandidate = {
      id: "u-legacy",
      participantID: "pt-legacy",
      leaseID: "lease-legacy",
      canSteer: true,
    };
    expect(steerCandidates([legacy], "room-1")).toEqual([legacy]);
  });
});

describe("resolveSteerTarget", () => {
  it("steers the manager when the manager is working in this room", () => {
    expect(resolveSteerTarget([worker, manager], "u-manager", "room-1")).toBe(manager);
  });

  it("does not fall back to a single worker while a manager identity is configured", () => {
    expect(resolveSteerTarget([worker], "u-manager", "room-1")).toBeUndefined();
  });

  it("does not fall back when the manager is in another room", () => {
    const managerElsewhere: SteerCandidate = { ...manager, roomID: "room-2" };
    expect(resolveSteerTarget([worker, managerElsewhere], "u-manager", "room-1")).toBeUndefined();
  });

  it("does not steer a manager thread turn", () => {
    const managerInThread: SteerCandidate = { ...manager, threadRootID: "root-1" };
    expect(resolveSteerTarget([managerInThread, worker], "u-manager", "room-1")).toBeUndefined();
  });

  it("steers the room turn when the manager also runs a thread turn", () => {
    // One row per active lease: a room turn and a thread turn are two rows with
    // the same identity, which is not ambiguity. The thread row is dropped by
    // steerCandidates and the room row is the target.
    const managerThread: SteerCandidate = {
      id: "u-manager",
      participantID: "pt-manager",
      leaseID: "lease-manager-thread",
      canSteer: true,
      roomID: "room-1",
      threadRootID: "root-1",
    };
    expect(resolveSteerTarget([managerThread, manager, worker], "u-manager", "room-1")).toBe(manager);
  });

  it("matches a manager recorded by participant id", () => {
    expect(resolveSteerTarget([worker, manager], "pt-manager", "room-1")).toBe(manager);
  });

  it("keeps the single-candidate fallback only when no manager identity exists", () => {
    expect(resolveSteerTarget([worker], undefined, "room-1")).toBe(worker);
    expect(resolveSteerTarget([worker], "", "room-1")).toBe(worker);
    expect(resolveSteerTarget([worker, secondWorker], "", "room-1")).toBeUndefined();
  });

  it("never guesses among multiple workers without a manager", () => {
    expect(resolveSteerTarget([worker, secondWorker], undefined, "room-1")).toBeUndefined();
  });

  it("prefers the exact manager id over a hash-stripped lookalike", () => {
    const lookalike: SteerCandidate = {
      id: "u-manager-deadbeef",
      participantID: "pt-manager-deadbeef",
      leaseID: "lease-lookalike",
      canSteer: true,
      roomID: "room-1",
    };
    const realManager: SteerCandidate = {
      id: "u-manager-cafebabe",
      participantID: "pt-manager-cafebabe",
      leaseID: "lease-real",
      canSteer: true,
      roomID: "room-1",
    };
    expect(resolveSteerTarget([lookalike, realManager], "pt-manager-cafebabe", "room-1")).toBe(realManager);
    expect(resolveSteerTarget([realManager, lookalike], "u-manager-cafebabe", "room-1")).toBe(realManager);
  });

  it("does not hand guidance to a lookalike when the configured manager cannot steer", () => {
    const steerlessManager: SteerCandidate = {
      id: "u-manager-cafebabe",
      participantID: "pt-manager-cafebabe",
      leaseID: "lease-manager",
      canSteer: false,
      roomID: "room-1",
    };
    const lookalike: SteerCandidate = {
      id: "u-manager-deadbeef",
      participantID: "pt-manager-deadbeef",
      leaseID: "lease-lookalike",
      canSteer: true,
      roomID: "room-1",
    };
    expect(
      resolveSteerTarget([lookalike, steerlessManager], "pt-manager-cafebabe", "room-1"),
    ).toBeUndefined();
  });

  it("does not hand guidance to a lookalike when the configured manager is idle", () => {
    // The idle manager has no work row at all, so nothing in the list answers to
    // its id. The lookalike's lease is valid, which is exactly why the fallback
    // must not reach for it.
    const lookalike: SteerCandidate = {
      id: "u-manager-deadbeef",
      participantID: "pt-manager-deadbeef",
      leaseID: "lease-lookalike",
      canSteer: true,
      roomID: "room-1",
    };
    expect(resolveSteerTarget([lookalike], "pt-manager-cafebabe", "room-1")).toBeUndefined();
    expect(resolveSteerTarget([lookalike], "u-manager-cafebabe", "room-1")).toBeUndefined();
  });

  it("refuses to pick between two rows that carry different suffixes", () => {
    const first: SteerCandidate = {
      id: "u-manager-cafebabe",
      participantID: "pt-manager-cafebabe",
      leaseID: "lease-first",
      canSteer: true,
      roomID: "room-1",
    };
    const second: SteerCandidate = {
      id: "u-manager-deadbeef",
      participantID: "pt-manager-deadbeef",
      leaseID: "lease-second",
      canSteer: true,
      roomID: "room-1",
    };
    // An id without a suffix is not evidence for either one.
    expect(resolveSteerTarget([first, second], "pt-manager", "room-1")).toBeUndefined();
  });

  it("does not let an unsuffixed manager row vouch for a suffixed worker", () => {
    const managerThread: SteerCandidate = {
      id: "pt-manager",
      participantID: "pt-manager",
      leaseID: "lease-thread",
      canSteer: true,
      roomID: "room-1",
      threadRootID: "thread-1",
    };
    const workerRoom: SteerCandidate = {
      id: "pt-manager-deadbeef",
      participantID: "pt-manager-deadbeef",
      leaseID: "lease-room",
      canSteer: true,
      roomID: "room-1",
    };
    // The unsuffixed row drops out with its thread turn; the suffixed worker is
    // another participant, so a single survivor is not evidence for it.
    expect(resolveSteerTarget([managerThread, workerRoom], "pt-manager", "room-1")).toBeUndefined();
  });

  it("matches a manager id recorded without the stable suffix", () => {
    const suffixed: SteerCandidate = {
      id: "u-manager-cafebabe",
      participantID: "pt-manager-cafebabe",
      leaseID: "lease-manager",
      canSteer: true,
      roomID: "room-1",
    };
    expect(resolveSteerTarget([suffixed], "pt-manager", "room-1")).toBe(suffixed);
    expect(resolveSteerTarget([suffixed], "manager", "room-1")).toBe(suffixed);
  });
});
