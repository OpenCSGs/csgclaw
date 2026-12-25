import fs from "node:fs";
import path from "node:path";
import { DesktopPlatform } from "../shared/desktopEnvironment";

export type Installation = {
  platform: NodeJS.Platform;
  windowsStore: boolean | undefined;
  packaged: boolean;
  executablePath: string;
};

export function squirrelVersion(directory: string): string | undefined {
  return /^app-((?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-[0-9a-z-]+(?:\.[0-9a-z-]+)*)?)$/i.exec(
    directory,
  )?.[1];
}

export function squirrelInstallRoot(options: Installation): string | undefined {
  const directory = path.dirname(options.executablePath);
  const root = path.dirname(directory);
  if (
    options.platform === DesktopPlatform.Windows &&
    !options.windowsStore &&
    options.packaged &&
    squirrelVersion(path.basename(directory)) &&
    path.basename(options.executablePath).toLowerCase() === "csgclaw.exe" &&
    fs.existsSync(path.join(root, "Update.exe"))
  )
    return root;
}
