import { post } from "@/api/client";

export function fetchDescriptionAccess(
  signal: AbortSignal,
  operation: "generate" | "interpret",
): Promise<{ allowed: boolean }> {
  const path =
    operation === "interpret" ? "api/v1/description-access?operation=interpret" : "api/v1/description-access";
  return post(path, {}, { signal });
}
