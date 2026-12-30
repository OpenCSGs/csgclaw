import type { ReactNode } from "react";
import { Tooltip } from "@/components/ui";

// The controls sit in a horizontal row. Keep the pointer path between them clear.
export function PanelTooltip({ content, children }: { content: string; children: ReactNode }) {
  return (
    <Tooltip
      content={content}
      disableHoverableContent
      delayDuration={400}
      contentProps={{ side: "bottom", sideOffset: 6 }}
    >
      {children}
    </Tooltip>
  );
}
