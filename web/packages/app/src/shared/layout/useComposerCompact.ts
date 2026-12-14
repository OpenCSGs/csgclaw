import { useLayoutEffect, type RefObject } from "react";

/** Fit the actual toolbar contents, including changes while the page is hidden. */
export function useComposerCompact(
  boxRef: RefObject<HTMLElement | null>,
  rowRef: RefObject<HTMLElement | null>,
  enabled = true,
): void {
  useLayoutEffect(() => {
    const box = boxRef.current;
    const row = rowRef.current;
    if (!enabled || !box || !row) return;
    let active = true;
    const apply = () => {
      // Hidden routes and intermediate layout states have no usable width.
      if (!active || box.clientWidth <= 0 || row.clientWidth <= 0) return;
      // The scrollable controls reserve space for send/stop even before the observer runs.
      // Their overflow no longer contributes to the outer row's scrollWidth.
      const controls = row.querySelector<HTMLElement>("[data-composer-controls]");
      const fits = () =>
        row.scrollWidth <= row.clientWidth + 1 && (!controls || controls.scrollWidth <= controls.clientWidth + 1);
      box.removeAttribute("data-compact");
      if (fits()) return;
      box.setAttribute("data-compact", "config");
      if (fits()) return;
      box.setAttribute("data-compact", "all");
    };
    // Do not defer to rAF: background tabs may never run that callback.
    const resize = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(apply);
    resize?.observe(box);
    resize?.observe(row);
    const mutation = typeof MutationObserver === "undefined" ? null : new MutationObserver(apply);
    mutation?.observe(row, {
      childList: true,
      characterData: true,
      subtree: true,
      attributeFilter: ["class", "style", "hidden"],
    });
    window.addEventListener("resize", apply);
    document.addEventListener("visibilitychange", apply);
    document.fonts?.addEventListener("loadingdone", apply);
    void document.fonts?.ready.then(apply);
    apply();
    return () => {
      active = false;
      resize?.disconnect();
      mutation?.disconnect();
      window.removeEventListener("resize", apply);
      document.removeEventListener("visibilitychange", apply);
      document.fonts?.removeEventListener("loadingdone", apply);
    };
  }, [boxRef, rowRef, enabled]);
}
