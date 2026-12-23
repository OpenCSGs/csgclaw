// Tracks who owns a browser view's input. While locked, human input is
// ignored by CDP; Agent input dispatched over CDP is applied by temporarily
// lifting the ignore flag. When `Input.setIgnoreInputEvents` is unavailable
// the gate degrades to capture-phase blocking inside the page preload, and
// the fallback state is sticky for the lifetime of the view.
export type BrowserInputGateDependencies = {
  setIgnoreInputEvents: (ignore: boolean) => Promise<boolean>;
  notifyFallback: (locked: boolean) => Promise<void>;
  log: (message: string, detail?: unknown) => void;
};

export class BrowserInputGate {
  private lockedValue = false;
  private fallbackValue = false;
  // CDP input cannot interleave: serialize lock transitions and Agent input
  // dispatch so a concurrent lock request cannot land between "temporarily
  // unlocked" and "dispatch finished".
  private queue: Promise<unknown> = Promise.resolve();

  get locked(): boolean {
    return this.lockedValue;
  }

  get degraded(): boolean {
    return this.fallbackValue;
  }

  setLocked(
    locked: boolean,
    deps: BrowserInputGateDependencies,
  ): Promise<void> {
    return this.enqueue(async () => {
      // Repeating the current ownership is common: every session start and
      // every control expiry re-asserts it. Skip the round trip.
      if (locked === this.lockedValue) return;
      this.lockedValue = locked;
      if (this.fallbackValue) {
        await deps.notifyFallback(locked);
        return;
      }
      const applied = await this.applyIgnore(locked, deps);
      if (applied) return;
      if (!locked) {
        // Nothing to release: the page is already accepting input.
        return;
      }
      await this.degrade(deps);
    });
  }

  runAgentInput<T>(
    deps: BrowserInputGateDependencies,
    dispatch: () => Promise<T>,
  ): Promise<T> {
    return this.enqueue(async () => {
      if (!this.lockedValue) return dispatch();
      if (this.fallbackValue) {
        // The preload gate is the only barrier in fallback mode; open it just
        // long enough for the injected input to reach the page.
        await deps.notifyFallback(false);
        try {
          return await dispatch();
        } finally {
          await deps.notifyFallback(true);
        }
      }
      const released = await this.applyIgnore(false, deps);
      try {
        return await dispatch();
      } finally {
        if (!released) {
          // The temporary release failed; the page is still locked, so the
          // dispatch above could not have reached it.
          await this.degrade(deps);
        } else if (!(await this.applyIgnore(true, deps))) {
          await this.degrade(deps);
        }
      }
    });
  }

  // Re-asserts the active lock after a document navigation without racing an
  // in-flight Agent input dispatch.
  reapplyLocked(
    deps: BrowserInputGateDependencies,
    onFallbackReapply?: () => void,
  ): Promise<void> {
    return this.enqueue(async () => {
      if (!this.lockedValue) return;
      if (this.fallbackValue) {
        onFallbackReapply?.();
        await deps.notifyFallback(true);
        return;
      }
      if (!(await this.applyIgnore(true, deps))) {
        await this.degrade(deps);
      }
    });
  }

  dispose(): void {
    this.lockedValue = false;
    this.queue = Promise.resolve();
  }

  private async degrade(deps: BrowserInputGateDependencies): Promise<void> {
    if (this.fallbackValue) return;
    this.fallbackValue = true;
    deps.log(
      "browser-input-gate-fallback",
      new Error("Input.setIgnoreInputEvents is unavailable."),
    );
    await deps.notifyFallback(this.lockedValue);
  }

  private async applyIgnore(
    ignore: boolean,
    deps: BrowserInputGateDependencies,
  ): Promise<boolean> {
    try {
      return await deps.setIgnoreInputEvents(ignore);
    } catch (error) {
      deps.log("browser-input-gate-error", error);
      return false;
    }
  }

  private enqueue<T>(task: () => Promise<T>): Promise<T> {
    const result = this.queue.then(task, task);
    this.queue = result.then(
      () => undefined,
      () => undefined,
    );
    return result;
  }
}
