const FILE_SIZE_UNITS = {
  decimal: { base: 1000, units: ["B", "KB", "MB", "GB", "TB", "PB", "EB"] },
  binary: { base: 1024, units: ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"] },
} as const;

export function formatFileSize(
  sizeBytes: number | null | undefined,
  system: keyof typeof FILE_SIZE_UNITS = "decimal",
): string {
  const { base, units } = FILE_SIZE_UNITS[system];
  let size = typeof sizeBytes === "number" && Number.isFinite(sizeBytes) ? Math.max(0, Math.floor(sizeBytes)) : 0;
  let unit = 0;
  while (size >= base && unit < units.length - 1) {
    size /= base;
    unit++;
  }
  size = Math.round(size * 10) / 10;
  // Rounding can move the value into the next unit.
  if (size >= base && unit < units.length - 1) {
    size /= base;
    unit++;
  }
  return `${size} ${units[unit]}`;
}
