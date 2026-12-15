import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { createTranslator, localizeAPIError } from "@/shared/i18n";
import type { AgentRuntime } from "@/models/agentRuntimes";
import { AgentRuntimeSection } from "./AgentRuntimeSection";

const installedDsh: AgentRuntime = {
  name: "dsh",
  label: "DeepSeek Harness",
  supported: true,
  installed: true,
  installable: true,
  status: "installed",
  path: "C:\\Users\\test\\.local\\bin\\dsh.cmd",
  version: "0.1.4",
  generation: "legacy",
  compatible: false,
};

const conflictMessage =
  'dsh_path_conflict: PATH resolves a different DSH installation: agents would start "C:\\stub\\bin\\dsh.exe" (0.1.4) instead of the newly installed launcher "C:\\Users\\test\\.local\\bin\\dsh.cmd" (0.1.5); remove the other DSH from PATH or put "C:\\Users\\test\\.local\\bin\\dsh.cmd" first in PATH';

describe("AgentRuntimeSection", () => {
  it("surfaces install conflicts even though the old DSH is still installed", () => {
    const t = createTranslator("zh");
    render(
      <AgentRuntimeSection
        runtimes={[installedDsh]}
        installError={localizeAPIError({ code: "dsh_path_conflict", message: conflictMessage }, t)}
        t={t}
      />,
    );

    const alert = screen.getByRole("alert");
    expect(alert.textContent).toContain("C:\\stub\\bin\\dsh.exe");
    expect(alert.textContent).toContain("C:\\Users\\test\\.local\\bin\\dsh.cmd");
    expect(alert.textContent).toContain("0.1.4");
    expect(alert.textContent).toContain("0.1.5");
    expect(alert.textContent).not.toContain("最低支持的 0.1.5");
    expect(alert.textContent).toContain("PATH 上有另一份 DSH 优先");
    expect(alert.textContent).not.toContain("PATH resolves a different DSH installation");
  });

  it("keeps the version hint when the last install left no error", () => {
    render(<AgentRuntimeSection runtimes={[installedDsh]} installError="" t={createTranslator("en")} />);

    const alert = screen.getByRole("alert");
    expect(alert.textContent).toContain("This DSH version is incompatible with CSGClaw");
  });
});
