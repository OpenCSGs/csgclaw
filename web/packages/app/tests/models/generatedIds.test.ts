import { webcrypto } from "node:crypto";
import { afterEach, expect, it, vi } from "vitest";
import { createAgentSessionID, isValidAgentSessionID } from "@/models/agentSessions";
import { newNotifierSubscriptionId } from "@/models/agents";
import { createAttachmentDrafts } from "@/models/attachments";
import { createQuoteChip } from "@/models/composerQuotes";
import { prepareMermaidBlocks } from "@/components/business/MessageContent/mermaid";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("keeps independent UI identifiers on HTTP without clock progress", () => {
  vi.useFakeTimers();
  vi.stubGlobal("crypto", { getRandomValues: webcrypto.getRandomValues.bind(webcrypto) });
  const file = new File(["same"], "same.txt");
  const ids = new Set<string>();
  for (let i = 0; i < 32; i++) {
    const session = createAgentSessionID();
    expect(isValidAgentSessionID(session)).toBe(true);
    const sub = newNotifierSubscriptionId();
    expect(sub).toMatch(/^sub-[0-9a-f]{32}$/);
    const draft = createAttachmentDrafts([file])[0];
    const quote = createQuoteChip({ messageID: "msg-123", text: "same" })!;
    const container = document.createElement("div");
    container.innerHTML = '<pre><code class="language-mermaid">graph TD</code></pre>';
    const block = prepareMermaidBlocks(container)[0];
    for (const id of [session, sub, draft.id, quote.id, block.dataset.blockId!]) {
      expect(id).toBeTruthy();
      expect(ids.has(id)).toBe(false);
      ids.add(id);
    }
  }
});
