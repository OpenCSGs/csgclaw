import { request } from "@/api/client";

export type PersonalDrive = { id: string; user_id: string; mount_point: string; can_open_locally: boolean };

export function getPersonalDrive(signal: AbortSignal) {
  return request<PersonalDrive>("api/v1/local/drive/personal", { method: "POST", json: {}, signal });
}
