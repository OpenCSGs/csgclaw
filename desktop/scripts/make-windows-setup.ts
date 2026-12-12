import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { sign, type SignToolOptions } from "@electron/windows-sign";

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
    const flag = process.platform === "win32" ? "/" : "-";
    execFileSync(compiler, [
      flag + "V2",
      flag + "DOUTPUT_EXE=" + output,
      flag + "DSQUIRREL_EXE=" + squirrelExe,
      flag + "DWINFSP_MSI=" + msi,
      flag + "DWINFSP_DLL=" + dll,
      flag + "DSETUP_ICON=" + icon,
      flag + "DPRODUCT_VERSION=" + version,
      path.join(__dirname, "windows-setup.nsi"),
    ], { stdio: "inherit" });
    if (signing) await sign({ ...signing, files: [output] });
    fs.renameSync(output, squirrelExe);
  } finally {
    fs.rmSync(work, { recursive: true, force: true });
  }
}
