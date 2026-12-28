export const WINDOWS_ROOT_LAUNCHER_RESOURCE_NAME = "csgclaw-launcher.exe";
export const WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX =
  "csgclaw-windows-launcher/v";
export const WINDOWS_ROOT_LAUNCHER_MARKER = `${WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX}1`;

export function windowsRootLauncherMarkerVersion(
  bytes: Uint8Array,
): number | undefined {
  const buffer = Buffer.from(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const start = buffer.indexOf(WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX, 0);
  if (start < 0) return undefined;
  let digits = "";
  for (
    let index = start + WINDOWS_ROOT_LAUNCHER_MARKER_PREFIX.length;
    index < buffer.length;
    index += 1
  ) {
    const character = buffer[index]!;
    if (character < 0x30 || character > 0x39) break;
    digits += String.fromCharCode(character);
  }
  return digits ? Number.parseInt(digits, 10) : undefined;
}
