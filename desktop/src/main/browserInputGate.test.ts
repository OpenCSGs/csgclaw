import assert from "node:assert/strict";
import test from "node:test";
import {
  BrowserInputGate,
  type BrowserInputGateDependencies,
} from "./browserInputGate";

type Call = { kind: "ignore"; ignore: boolean } | { kind: "notify"; locked: boolean };

function harness(options: { ignoreAvailable?: boolean; throwOnIgnore?: boolean } = {}) {
  const calls: Call[] = [];
  const logs: string[] = [];
  let applied = 0;
  let active = 0;
  let maxActive = 0;
  const deps: BrowserInputGateDependencies = {
    setIgnoreInputEvents: async (ignore) => {
      calls.push({ kind: "ignore", ignore });
      if (options.throwOnIgnore) throw new Error("debugger detached");
      return (options.ignoreAvailable ?? true) ? true : false;
    },
    notifyFallback: async (locked) => {
      calls.push({ kind: "notify", locked });
      applied += locked ? 1 : -1;
    },
    log: (message) => logs.push(message),
  };
  const dispatch = async (value: string): Promise<string> => {
    active += 1;
    maxActive = Math.max(maxActive, active);
    await new Promise((resolve) => setTimeout(resolve, 5));
    active -= 1;
    return value;
  };
  return {
    gate: new BrowserInputGate(),
    deps,
    calls,
    logs,
    dispatch,
    applied: () => applied,
    maxActive: () => maxActive,
  };
}

test("unlocked views dispatch Agent input without touching the gate", async () => {
  const harnessed = harness();
  const result = await harnessed.gate.runAgentInput(harnessed.deps, () =>
    harnessed.dispatch("ok"),
  );
  assert.equal(result, "ok");
  assert.equal(harnessed.gate.locked, false);
  assert.equal(harnessed.gate.degraded, false);
  assert.deepEqual(harnessed.calls, []);
});

test("locking ignores human input and Agent input only lifts it briefly", async () => {
  const harnessed = harness();
  await harnessed.gate.setLocked(true, harnessed.deps);
  assert.equal(harnessed.gate.locked, true);
  assert.deepEqual(harnessed.calls, [{ kind: "ignore", ignore: true }]);

  const result = await harnessed.gate.runAgentInput(harnessed.deps, () =>
    harnessed.dispatch("clicked"),
  );
  assert.equal(result, "clicked");
  assert.deepEqual(harnessed.calls, [
    { kind: "ignore", ignore: true },
    { kind: "ignore", ignore: false },
    { kind: "ignore", ignore: true },
  ]);
  assert.equal(harnessed.gate.degraded, false);

  await harnessed.gate.setLocked(false, harnessed.deps);
  assert.equal(harnessed.gate.locked, false);
  assert.deepEqual(harnessed.calls.at(-1), { kind: "ignore", ignore: false });
});

test("unlocking an already unlocked view is a no-op", async () => {
  const harnessed = harness({ ignoreAvailable: false });
  await harnessed.gate.setLocked(false, harnessed.deps);
  assert.equal(harnessed.gate.degraded, false);
  assert.deepEqual(harnessed.calls, []);
  assert.deepEqual(harnessed.logs, []);
});

test("missing CDP support degrades to the preload gate exactly once", async () => {
  const harnessed = harness({ ignoreAvailable: false });
  await harnessed.gate.setLocked(true, harnessed.deps);
  assert.equal(harnessed.gate.degraded, true);
  assert.equal(harnessed.gate.locked, true);
  assert.deepEqual(harnessed.logs, ["browser-input-gate-fallback"]);
  assert.deepEqual(harnessed.calls, [
    { kind: "ignore", ignore: true },
    { kind: "notify", locked: true },
  ]);

  await harnessed.gate.setLocked(true, harnessed.deps);
  // Re-asserting the lock it already holds must not churn the gate again.
  assert.equal(harnessed.calls.length, 2);
  assert.equal(harnessed.applied(), 1);

  // Agent input opens and closes the preload barrier; CDP is never retried.
  await harnessed.gate.runAgentInput(harnessed.deps, () =>
    harnessed.dispatch("typed"),
  );
  assert.deepEqual(harnessed.calls.slice(2), [
    { kind: "notify", locked: false },
    { kind: "notify", locked: true },
  ]);
  assert.equal(harnessed.applied(), 1);
  assert.deepEqual(harnessed.logs, ["browser-input-gate-fallback"]);
});

test("a failing ignore call raises the fallback instead of unlocking the page", async () => {
  const harnessed = harness({ throwOnIgnore: true });
  await harnessed.gate.setLocked(true, harnessed.deps);
  assert.equal(harnessed.gate.degraded, true);
  assert.deepEqual(harnessed.logs, [
    "browser-input-gate-error",
    "browser-input-gate-fallback",
  ]);
  assert.deepEqual(harnessed.calls.at(-1), { kind: "notify", locked: true });
});

test("concurrent Agent input is serialized so human input is never exposed", async () => {
  const harnessed = harness();
  await harnessed.gate.setLocked(true, harnessed.deps);
  const results = await Promise.all([
    harnessed.gate.runAgentInput(harnessed.deps, () => harnessed.dispatch("a")),
    harnessed.gate.runAgentInput(harnessed.deps, () => harnessed.dispatch("b")),
    harnessed.gate.runAgentInput(harnessed.deps, () => harnessed.dispatch("c")),
  ]);
  assert.deepEqual(results, ["a", "b", "c"]);
  assert.equal(harnessed.maxActive(), 1);
  const ignores = harnessed.calls.filter((call) => call.kind === "ignore");
  assert.deepEqual(
    ignores.map((call) => (call.kind === "ignore" ? call.ignore : null)),
    // Every dispatch re-locks before the next one starts.
    [true, false, true, false, true, false, true],
  );
  assert.equal(harnessed.gate.degraded, false);
});

test("the gate state survives a dispatch error and re-locks the page", async () => {
  const harnessed = harness();
  await harnessed.gate.setLocked(true, harnessed.deps);
  await assert.rejects(
    harnessed.gate.runAgentInput(harnessed.deps, async () => {
      throw new Error("CDP failed");
    }),
    /CDP failed/,
  );
  assert.equal(harnessed.gate.locked, true);
  assert.equal(harnessed.gate.degraded, false);
  assert.deepEqual(harnessed.calls.at(-1), { kind: "ignore", ignore: true });
});

test("reapplyLocked queues behind in-flight Agent input instead of locking mid-gesture", async () => {
  const harnessed = harness();
  await harnessed.gate.setLocked(true, harnessed.deps);
  harnessed.calls.length = 0;

  let releaseDispatch!: () => void;
  const inputPromise = harnessed.gate.runAgentInput(harnessed.deps, async () => {
    await new Promise<void>((resolve) => {
      releaseDispatch = resolve;
    });
    return "clicked";
  });
  // Allow runAgentInput to enter dispatch (ignore=false).
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(harnessed.calls, [{ kind: "ignore", ignore: false }]);

  // Document finish-load tries to re-apply lock while dispatch is active: must wait.
  const reapplyPromise = harnessed.gate.reapplyLocked(harnessed.deps);
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(harnessed.calls, [{ kind: "ignore", ignore: false }]);

  releaseDispatch();
  assert.equal(await inputPromise, "clicked");
  await reapplyPromise;
  assert.deepEqual(harnessed.calls, [
    { kind: "ignore", ignore: false },
    { kind: "ignore", ignore: true },
    { kind: "ignore", ignore: true },
  ]);
});

test("dispose forgets the lock without emitting further commands", async () => {
  const harnessed = harness();
  await harnessed.gate.setLocked(true, harnessed.deps);
  const before = harnessed.calls.length;
  harnessed.gate.dispose();
  assert.equal(harnessed.gate.locked, false);
  assert.equal(harnessed.calls.length, before);
});
