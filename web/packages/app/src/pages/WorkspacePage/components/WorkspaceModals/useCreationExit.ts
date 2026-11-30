import { useRef, useState, type FocusEvent } from "react";

export function useCreationExit(dirty: boolean, busy: boolean) {
  const [opener] = useState(() => (document.activeElement instanceof HTMLElement ? document.activeElement : null));
  const [pendingExit, setPendingExit] = useState<(() => void) | null>(null);
  const editingFocus = useRef<HTMLElement | null>(null);

  function requestExit(exit: () => void) {
    if (busy || pendingExit) return;
    if (!dirty) {
      exit();
      return;
    }

    setPendingExit(() => exit);
  }

  return {
    requestExit,
    rememberEditingFocus: (event: FocusEvent<HTMLDivElement>) => {
      const { currentTarget, target } = event;
      if (
        target instanceof HTMLElement &&
        target !== currentTarget &&
        currentTarget.contains(target) &&
        target.closest('[role="dialog"]') === currentTarget
      ) {
        editingFocus.current = target;
      }
    },
    restoreOpener: (event: Event) => {
      event.preventDefault();
      if (opener?.isConnected) opener.focus();
    },
    confirmation: {
      open: pendingExit !== null,
      onContinue: () => setPendingExit(null),
      onDiscard: () => {
        if (busy) return;
        editingFocus.current = null;
        setPendingExit(null);
        pendingExit?.();
      },
      onCloseAutoFocus: (event: Event) => {
        event.preventDefault();
        if (editingFocus.current?.isConnected) editingFocus.current.focus();
      },
    },
  };
}
