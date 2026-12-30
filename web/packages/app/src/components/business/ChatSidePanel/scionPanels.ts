import type { ChatSideTab } from "@/models/chatSidePanel";

// These views share the side panel, but their navigation belongs in the room header.
export const scionPanelLabels = {
  tasks: "scionIssuesShortcut",
  files: "chatFiles",
  reviews: "scionReviews",
} as const;

export function isScionPanel(tab: ChatSideTab): tab is Extract<ChatSideTab, { kind: keyof typeof scionPanelLabels }> {
  return Object.hasOwn(scionPanelLabels, tab.kind);
}
