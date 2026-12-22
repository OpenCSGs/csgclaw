import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import type { ShortcutDetails } from "electron";
import {
  squirrelInstallRoot,
  squirrelVersion,
  type Installation,
} from "./squirrelInstall";
import { windowsAppUserModelID } from "./windowsTaskbar";

type ShortcutShell = {
  readShortcutLink(shortcutPath: string): ShortcutDetails;
  writeShortcutLink(
    shortcutPath: string,
    operation: "update",
    options: ShortcutDetails,
  ): boolean;
};

export type WindowsShortcutIconOptions = Installation & {
  appData: string;
  userData: string;
  desktop: string;
  iconPath: string;
  shell: ShortcutShell;
  onError: (error: unknown) => void;
};

export function isInstalledSquirrelShortcut(
  shortcut: ShortcutDetails,
  installRoot: string,
): boolean {
  if (shortcut.appUserModelId !== windowsAppUserModelID) return false;
  const target = path.win32.normalize(shortcut.target).toLowerCase();
  const root = path.win32.normalize(installRoot).toLowerCase();
  if (target === path.win32.join(root, "csgclaw.exe")) return true;
  return (
    target === path.win32.join(root, "update.exe") &&
    /^--processStart\s+(?:"CSGClaw\.exe"|CSGClaw\.exe)\s*$/i.test(
      (shortcut.args ?? "").trim(),
    )
  );
}

export function syncWindowsShortcutIcon(
  options: WindowsShortcutIconOptions,
): string {
  const { iconPath } = options;
  const installRoot = squirrelInstallRoot(options);
  if (!installRoot) return iconPath;

  try {
    // Pins can outlive app-<version>. Keep immutable icon resources outside it,
    // so Squirrel deleting an old release cannot leave a pin with a missing icon.
    const bytes = fs.readFileSync(iconPath);
    const digest = createHash("sha256").update(bytes).digest("hex");
    const iconDirectory = path.join(options.userData, "taskbar-icons");
    const persistentIcon = path.join(iconDirectory, `${digest}.ico`);
    fs.mkdirSync(iconDirectory, { recursive: true });
    if (!fs.existsSync(persistentIcon))
      fs.writeFileSync(persistentIcon, bytes, { flag: "wx" });

    const programs = path.join(
      options.appData,
      "Microsoft",
      "Windows",
      "Start Menu",
      "Programs",
    );
    const publisher = path.join(programs, "OpenCSG");
    const menuLinks: string[] = [];
    const directories = [
      programs,
      publisher,
      options.desktop,
      path.join(
        options.appData,
        "Microsoft",
        "Internet Explorer",
        "Quick Launch",
        "User Pinned",
        "TaskBar",
      ),
    ];
    for (const directory of directories) {
      let entries: fs.Dirent[];
      try {
        entries = fs.readdirSync(directory, { withFileTypes: true });
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== "ENOENT")
          options.onError(error);
        continue;
      }
      for (const entry of entries) {
        if (
          !entry.isFile() ||
          path.extname(entry.name).toLowerCase() !== ".lnk"
        )
          continue;
        const shortcutPath = path.join(directory, entry.name);
        try {
          const shortcut = options.shell.readShortcutLink(shortcutPath);
          if (!isInstalledSquirrelShortcut(shortcut, installRoot)) continue;
          // Only migrate Squirrel's own working directories. A stable launcher
          // may also be used by custom shortcuts with a different working path.
          const cwd = path.win32.normalize(shortcut.cwd || "").toLowerCase();
          const root = path.win32.normalize(installRoot).toLowerCase();
          const versioned =
            path.win32.dirname(cwd) === root &&
            squirrelVersion(path.win32.basename(cwd));
          const standard =
            /^CSGClaw(?: \(\d+\))?\.lnk$/i.test(entry.name) &&
            (path.win32.basename(shortcut.target).toLowerCase() ===
              "update.exe" ||
              !shortcut.args);
          // Electron's update operation preserves omitted fields, including the
          // target and AUMID, even though its types require a target.
          const fields = {} as ShortcutDetails;
          if (standard && versioned) fields.cwd = installRoot;
          if (shortcut.icon !== persistentIcon || shortcut.iconIndex !== 0) {
            fields.icon = persistentIcon;
            fields.iconIndex = 0;
          }
          if (
            Object.keys(fields).length &&
            !options.shell.writeShortcutLink(shortcutPath, "update", fields)
          ) {
            throw new Error(
              "Could not update CSGClaw shortcut: " + shortcutPath,
            );
          }
          if (
            standard &&
            (versioned || cwd === root) &&
            (directory === programs || directory === publisher)
          ) {
            menuLinks.push(shortcutPath);
          }
        } catch (error) {
          options.onError(error);
        }
      }
    }
    // Never remove the only entry or a user-created pin. Require a successfully
    // synchronized publisher shortcut before removing historical menu copies.
    const canonical = menuLinks.find(
      (file) =>
        path.dirname(file) === publisher &&
        path.basename(file).toLowerCase() === "csgclaw.lnk",
    );
    if (canonical) {
      for (const file of menuLinks) {
        if (file === canonical) continue;
        try {
          fs.unlinkSync(file);
        } catch (error) {
          options.onError(error);
        }
      }
    }
    return persistentIcon;
  } catch (error) {
    options.onError(error);
    return iconPath;
  }
}
