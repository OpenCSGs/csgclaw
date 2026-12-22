import { useEffect, useState } from "react";
import { desktopCommand } from "@/api/computerUse";
import { Button } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";

type PermissionHelp = { can_open: boolean; host?: string };

export function DesktopPermissionHelp({ room, code, t }: { room: string; code: string; t: TranslateFn }) {
  const [help, setHelp] = useState<PermissionHelp>();
  const [state, setState] = useState<"idle" | "opening" | "opened" | "failed">("idle");
  const screen = code === "desktop_screen_permission";
  useEffect(() => {
    let active = true;
    desktopCommand<PermissionHelp>(room, { action: "permission_help" }).then(
      (result) => {
        if (active) setHelp(result);
      },
      () => {
        if (active) setHelp({ can_open: false });
      },
    );
    return () => {
      active = false;
    };
  }, [room]);
  async function open() {
    setState("opening");
    try {
      await desktopCommand(room, { action: screen ? "open_screen_settings" : "open_input_settings" });
      setState("opened");
    } catch {
      setState("failed");
    }
  }
  return (
    <div className="flex flex-col items-start gap-2">
      <span role="alert">
        {help?.host
          ? t(screen ? "computerUse.screenHost" : "computerUse.inputHost", { host: help.host })
          : t(`computerUse.${code}`)}
      </span>
      {help?.can_open ? (
        <Button type="button" variant="secondaryGray" disabled={state === "opening"} onClick={() => void open()}>
          {t(screen ? "computerUse.openScreenSettings" : "computerUse.openInputSettings")}
        </Button>
      ) : null}
      {state === "failed" ? <span role="alert">{t("computerUse.settingsFailed")}</span> : null}
      {state === "opened" ? <span role="status">{t("computerUse.settingsOpened")}</span> : null}
    </div>
  );
}
