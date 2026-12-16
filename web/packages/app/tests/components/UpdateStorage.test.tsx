import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createTranslator } from "@/shared/i18n";
import * as platform from "@/shared/platform/desktopBridge";
import { UpdateStorage } from "@/pages/SettingsPage/sections/UpdateStorage";
import { UpgradeModal } from "@/pages/WorkspacePage/components/WorkspaceModals/UpgradeModal";

const t = createTranslator("en");
const usage = {
  currentBytes: 1024 ** 3,
  versions: [{ version: "0.10.0", bytes: 8192 }],
  cacheBytes: 4096,
  reservedBytes: 2048,
};

function setup() {
  const bridge = {
    getUpdateStorage: vi.fn().mockResolvedValue(usage),
    cleanUpdateStorage: vi.fn().mockResolvedValue(undefined),
  };
  vi.spyOn(platform, "getDesktopBridge").mockReturnValue(bridge as unknown as platform.DesktopBridge);
  return bridge;
}

afterEach(() => vi.restoreAllMocks());

it("keeps the previous version by default and sends an explicit opt-out", async () => {
  setup();
  const onApply = vi.fn();
  const user = userEvent.setup();
  render(
    <UpgradeModal
      t={t}
      onApply={onApply}
      onClose={vi.fn()}
      upgradePhase="idle"
      upgradeStatus={{
        current_version: "0.11.0",
        latest_version: "0.12.0",
        update_available: true,
        auto_upgrade_supported: true,
        auto_upgrade_unsupported_reason: "",
        downloaded: true,
        channel: "release",
        checking: false,
        upgrading: false,
        last_checked_at: "",
        last_error: "",
        last_error_kind: "",
        last_error_log_path: "",
        manual_restart_required: false,
      }}
    />,
  );
  const checkbox = await screen.findByRole("checkbox", { name: /Keep the previous version.*1 GiB/ });
  expect(checkbox).toBeChecked();
  expect(screen.getByText(t("keepPreviousVersionHint"))).toBeVisible();
  await user.click(checkbox);
  await user.click(screen.getByRole("button", { name: t("upgradeConfirm") }));
  expect(onApply).toHaveBeenCalledWith(false);
});

it("confirms each category separately, refreshes after failure and allows retry", async () => {
  const bridge = setup();
  const user = userEvent.setup();
  vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValue(true);
  render(<UpdateStorage t={t} disabled={false} />);
  const old = await screen.findByRole("button", { name: "Remove old versions" });
  expect(screen.getByText(/v0.10.0/)).toBeVisible();
  expect(screen.getByText(/2 KiB/)).toBeVisible();
  await user.click(old);
  expect(bridge.cleanUpdateStorage).not.toHaveBeenCalled();
  bridge.cleanUpdateStorage.mockRejectedValueOnce(new Error("busy"));
  await user.click(old);
  expect(await screen.findByRole("alert")).toBeVisible();
  bridge.getUpdateStorage.mockResolvedValueOnce({ ...usage, versions: [] });
  await user.click(screen.getByRole("button", { name: "Remove old versions" }));
  expect(await screen.findByRole("button", { name: "Remove old versions" })).toBeDisabled();
  bridge.getUpdateStorage.mockResolvedValueOnce({ ...usage, versions: [], cacheBytes: 0 });
  await user.click(screen.getByRole("button", { name: "Clear packages" }));
  expect(await screen.findByRole("button", { name: "Clear packages" })).toBeDisabled();
  expect(bridge.cleanUpdateStorage.mock.calls).toEqual([["versions"], ["versions"], ["cache"]]);
});

it("does not show cleanup controls in a browser", () => {
  const { container } = render(<UpdateStorage t={t} disabled={false} />);
  expect(container).toBeEmptyDOMElement();
});
