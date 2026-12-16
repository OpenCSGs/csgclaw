import { useEffect, useState } from "react";
import { getDesktopBridge, type DesktopUpdateStorage } from "@/shared/platform/desktopBridge";

export function useDesktopUpdateStorage() {
  const [storage, setStorage] = useState<DesktopUpdateStorage | null>(null);
  const [failed, setFailed] = useState(false);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const bridge = getDesktopBridge();
    if (!bridge?.getUpdateStorage || !bridge.cleanUpdateStorage) return;
    let active = true;
    void bridge.getUpdateStorage().then(
      (data) => {
        if (active) setStorage(data);
      },
      () => {
        if (active) setFailed(true);
      },
    );
    return () => {
      active = false;
    };
  }, [revision]);

  function refresh() {
    setStorage(null);
    setFailed(false);
    setRevision((value) => value + 1);
  }
  return { storage, failed, refresh };
}
