import { pickHostDirectoryRequest } from "@/api/agents";

export function nativeDirectoryPickerAvailable(): boolean {
  if (typeof window === "undefined") return false;
  return Boolean(window.csgclawDesktop) || ["localhost", "127.0.0.1", "[::1]"].includes(location.hostname);
}

export async function pickLocalDirectoryPath(): Promise<string | null | undefined> {
  const picked = await pickHostDirectoryRequest();
  if (picked.status === "selected") return picked.path;
  if (picked.status === "canceled") return null;
  return undefined;
}
