import { spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import type { SignToolOptions } from "@electron/windows-sign";
import { signWindowsFiles } from "../src/shared/windowsSigning";

export async function makeWindowsSetup(
  squirrelExe: string,
  msi: string,
  icon: string,
  arch: string,
  version: string,
  signing?: SignToolOptions,
): Promise<void> {
  const dlls: Record<string, string> = {
    x64: "winfsp-x64.dll",
    arm64: "winfsp-a64.dll",
    ia32: "winfsp-x86.dll",
  };
  const dll = dlls[arch];
  if (!dll) throw new Error(`Unsupported Windows installer architecture: ${arch}`);
  const work = fs.mkdtempSync(path.join(path.dirname(squirrelExe), "setup-"));
  try {
    const output = path.join(work, path.basename(squirrelExe));
    const programFiles = process.env["ProgramFiles(x86)"] || process.env.ProgramFiles;
    const installed = programFiles && path.join(programFiles, "NSIS", "makensis.exe");
    const compiler = installed && fs.existsSync(installed) ? installed : "makensis";
    const isWindows = process.platform === "win32";
    const flag = isWindows ? "/" : "-";
    const logPath = `${squirrelExe}.nsis.log`;
    const log = fs.openSync(logPath, "w");
    try {
      const result = spawnSync(compiler, [
        flag + "V4",
        flag + "INPUTCHARSET", "UTF8",
        ...(isWindows ? ["/OUTPUTCHARSET", "UTF8"] : []),
        flag + "DOUTPUT_EXE=" + output,
        flag + "DSQUIRREL_EXE=" + squirrelExe,
        flag + "DWINFSP_MSI=" + msi,
        flag + "DWINFSP_DLL=" + dll,
        flag + "DSETUP_ICON=" + icon,
        flag + "DPRODUCT_VERSION=" + version,
        path.join(__dirname, "windows-setup.nsi"),
      ], { stdio: ["ignore", log, log] });
      if (result.error) throw result.error;
      if (result.status !== 0) {
        const tail = fs.readFileSync(logPath, "utf8").trimEnd().split(/\r?\n/).slice(-6).join("\n");
        throw new Error(`makensis failed (${result.signal ?? result.status}). See ${logPath}\n${tail}`);
      }
    } finally {
      fs.closeSync(log);
    }
    if (signing) await signWindowsFiles(signing, [output]);
    fs.renameSync(output, squirrelExe);
  } finally {
    fs.rmSync(work, { recursive: true, force: true });
  }
}
