const CONVERSATION_INERT_SELECTOR = "[data-chat-inert]";

/**
 * Inert only the conversation regions that sit behind a docked or overlay chat
 * side panel.
 *
 * Do not walk `panel.parentElement.children`: when the panel is portaled outside
 * `.chat-panel` (or mounted under the workspace root), that walk also inerts
 * the workspace shell and the sidebar. The sidebar then stops receiving hover
 * and click events with no visual change and no console error, which looks like
 * a completely dead sidebar.
 *
 * Returns a restore function so callers can undo the change without clobbering
 * an `inert` value that was already present.
 */
export function setConversationInert(container: Element | null | undefined, inert: boolean): () => void {
  if (!container) return () => {};
  // The workspace shell owns the sidebar. Inerting it would silently swallow
  // every sidebar click and hover, so refuse the whole subtree in that case.
  if (container.querySelector("[data-workspace-sidebar]")) return () => {};
  const targets = Array.from(container.querySelectorAll<HTMLElement>(CONVERSATION_INERT_SELECTOR));
  const previous = targets.map((target) => target.hasAttribute("inert"));
  targets.forEach((target) => {
    target.toggleAttribute("inert", inert);
  });
  return () => {
    targets.forEach((target, index) => {
      target.toggleAttribute("inert", previous[index]);
    });
  };
}
