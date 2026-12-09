import { afterEach, describe, expect, it } from "vitest";
import { setConversationInert } from "./conversationInert";

function renderShell() {
  document.body.innerHTML = `
    <div id="root">
      <div class="app-shell">
        <aside data-workspace-sidebar>
          <button id="new-task">New task</button>
        </aside>
        <main class="chat-panel">
          <header data-chat-inert="header"></header>
          <div data-chat-inert="messages"></div>
          <footer data-chat-inert="composer"></footer>
          <aside id="chat-side-panel"></aside>
        </main>
      </div>
    </div>`;
}

afterEach(() => {
  document.body.innerHTML = "";
});

describe("setConversationInert", () => {
  it("inerts conversation regions without touching the shell or sidebar", () => {
    renderShell();

    const restore = setConversationInert(document.querySelector(".chat-panel"), true);

    const regions = [...document.querySelectorAll("[data-chat-inert]")];
    expect(regions).toHaveLength(3);
    expect(regions.every((region) => region.hasAttribute("inert"))).toBe(true);

    // A portaled panel must never take the workspace shell down with it.
    expect(document.getElementById("root")?.hasAttribute("inert")).toBe(false);
    expect(document.querySelector(".app-shell")?.hasAttribute("inert")).toBe(false);
    expect(document.querySelector("[data-workspace-sidebar]")?.hasAttribute("inert")).toBe(false);
    expect(document.getElementById("new-task")?.closest("[inert]")).toBeNull();

    restore();
    expect(regions.some((region) => region.hasAttribute("inert"))).toBe(false);
  });

  it("refuses a container that owns the sidebar", () => {
    renderShell();

    const restore = setConversationInert(document.getElementById("root"), true);

    expect([...document.querySelectorAll("[data-chat-inert]")].some((region) => region.hasAttribute("inert"))).toBe(
      false,
    );
    expect(document.querySelector("[data-workspace-sidebar]")?.hasAttribute("inert")).toBe(false);
    restore();
  });

  it("restores an inert value that was already present", () => {
    renderShell();
    const header = document.querySelector<HTMLElement>('[data-chat-inert="header"]')!;
    header.setAttribute("inert", "");

    const restore = setConversationInert(document.querySelector(".chat-panel"), false);
    expect(header.hasAttribute("inert")).toBe(false);

    restore();
    expect(header.hasAttribute("inert")).toBe(true);
  });

  it("is a no-op without a container", () => {
    renderShell();
    const restore = setConversationInert(null, true);
    expect(() => restore()).not.toThrow();
    expect(document.querySelector("[data-chat-inert]")?.hasAttribute("inert")).toBe(false);
  });
});
