import fs from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { windowsRootLauncherMarkerVersion } from "./windowsRootLauncher";

export const requiredSquirrelVendorFiles = [
  "Squirrel.exe",
  "StubExecutable.exe",
  "WriteZipToSetup.exe",
  "nuget.exe",
  "SyncReleases.exe",
  "Setup.exe",
  "rcedit.exe",
  "7z.exe",
  "7z.dll",
  "template.wxs",
] as const;

export type PrepareSquirrelVendorOptions = {
  desktopRoot: string;
  launcherPath: string;
  destination: string;
  vendorSource?: string;
};

export function resolveElectronWinstallerVendor(desktopRoot: string): string {
  const require = createRequire(path.join(desktopRoot, "package.json"));
  const packageJson = require.resolve("electron-winstaller/package.json");
  return path.join(path.dirname(packageJson), "vendor");
}

export function verifySquirrelVendorDirectory(vendorDirectory: string): void {
  const missing = requiredSquirrelVendorFiles.filter(
    (file) => !fs.existsSync(path.join(vendorDirectory, file)),
  );
  if (missing.length > 0) {
    throw new Error(
      `Squirrel vendor directory ${vendorDirectory} is missing ${missing.join(
        ", ",
      )}. Run the desktop pnpm install so electron-winstaller's postinstall generates the 7z helpers.`,
    );
  }
}

function copyDirectory(source: string, destination: string): void {
  fs.mkdirSync(destination, { recursive: true });
  for (const entry of fs.readdirSync(source, { withFileTypes: true })) {
    const from = path.join(source, entry.name);
    const to = path.join(destination, entry.name);
    if (entry.isDirectory()) {
      copyDirectory(from, to);
    } else if (entry.isFile()) {
      fs.copyFileSync(from, to);
    }
  }
}

export function prepareSquirrelVendor(
  options: PrepareSquirrelVendorOptions,
): string {
  const source = path.resolve(
    options.vendorSource ??
      resolveElectronWinstallerVendor(options.desktopRoot),
  );
  const destination = path.resolve(options.destination);
  if (source === destination) {
    throw new Error("Squirrel vendor destination must differ from its source");
  }
  verifySquirrelVendorDirectory(source);

  let launcher: Buffer;
  try {
    launcher = fs.readFileSync(options.launcherPath);
  } catch (error) {
    throw new Error(
      `Windows root launcher is missing at ${options.launcherPath}. Run the desktop backend bundle (scripts/build.ps1 or scripts/package-desktop-backend.sh) before pnpm make.`,
      { cause: error },
    );
  }
  if (windowsRootLauncherMarkerVersion(launcher) === undefined) {
    throw new Error(
      `Windows root launcher ${options.launcherPath} is missing its version marker`,
    );
  }

  fs.rmSync(destination, { recursive: true, force: true });
  fs.mkdirSync(path.dirname(destination), { recursive: true });
  copyDirectory(source, destination);
  fs.writeFileSync(path.join(destination, "StubExecutable.exe"), launcher);
  verifySquirrelVendorDirectory(destination);
  return destination;
}
