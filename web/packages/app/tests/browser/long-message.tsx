// Open /tests/browser/long-message.html on the app's Vite dev server.
import "csgclaw-ui/styles.css";
import "@/shared/styles/globals.css";
import "@/components/business/ConversationPane/ConversationPane.css";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import { MessageContent } from "@/components/business/MessageContent";
import { createTranslator } from "@/shared/i18n";

const root = createRoot(document.getElementById("root")!);
const result = document.querySelector("output")!;
const t = createTranslator("en");

function check(condition: boolean, failure: string) {
  if (condition) return;
  result.textContent = failure;
  throw new Error(failure);
}

for (const count of [8, 9]) {
  const content = Array.from({ length: count }, (_, i) => `L${i + 1}`).join("\n");
  flushSync(() => {
    root.render(
      <div className="message-row own">
        <div className="message-bubble">
          <MessageContent collapsible content={content} t={t} />
        </div>
      </div>,
    );
  });
  await document.fonts.ready;
  await new Promise(requestAnimationFrame);
  const bubble = document.querySelector(".message-bubble")!;
  const paragraph = bubble.querySelector("p")!;
  const lineHeight = parseFloat(getComputedStyle(paragraph).lineHeight);
  const viewport = paragraph.parentElement!.parentElement!;
  check(viewport.clientHeight === 8 * lineHeight, "The preview must show eight complete lines");
  const toggle = bubble.querySelector('button[aria-expanded="false"]');
  check(Boolean(toggle) === (count === 9), "Only the ninth line should trigger folding");
  if (toggle) {
    const button = toggle.getBoundingClientRect();
    const bounds = bubble.getBoundingClientRect();
    check(button.left >= bounds.left && button.right <= bounds.right, "The Expand button must fit the bubble");
  }
}
result.textContent = "Passed";
