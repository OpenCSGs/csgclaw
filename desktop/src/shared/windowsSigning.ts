import { sign, type SignToolOptions } from "@electron/windows-sign";

/**
 * `@electron/windows-sign` invokes signtool.exe directly, and
 * electron-winstaller's MakerSquirrel signing path also shells out to a
 * Windows signing tool. Keep the host support check in one place so every
 * signing entry point (packager, postPackage, MakerSquirrel, Setup) agrees on
 * whether signing can run here instead of failing with EACCES/ENOEXEC on a
 * non-Windows host.
 */
export function assertWindowsSigningSupported(
  signing: SignToolOptions | undefined,
  platform: NodeJS.Platform = process.platform,
): void {
  if (!signing || platform === "win32") return;
  throw new Error(
    `Windows code signing is only supported on Windows hosts (current host: ${platform}). ` +
      "Cross-build without signing, or run the signed build on Windows.",
  );
}

export async function signWindowsFiles(
  signing: SignToolOptions,
  files: string[],
  platform: NodeJS.Platform = process.platform,
): Promise<void> {
  assertWindowsSigningSupported(signing, platform);
  await sign({ ...signing, files });
}
