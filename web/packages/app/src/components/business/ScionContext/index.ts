import { createContext } from "react";
import type { ReactNode } from "react";
import type { ScionIssue } from "@/api/scionRooms";
import type { IMMessage } from "@/models/conversations";
import type { RoomTarget } from "@/models/scionRoomReference";
export type Target = RoomTarget;
export type IssueNeighbor = Pick<ScionIssue, "number" | "title">;
export type IssueNavigation = {
  number: number;
  index: number;
  total: number;
  previous?: IssueNeighbor;
  next?: IssueNeighbor;
};
export type ScionActions = {
  cite: (target: Target) => void;
  selected: (target: Target) => boolean;
  disabled?: boolean;
  followLink?: (event: React.MouseEvent) => void;
  fileLink?: { path: string; revision: string };
  binary?: (path: string, revision: string) => File | undefined;
  openIssue?: (issue: ScionIssue, trigger: HTMLElement, fromList?: boolean) => void;
  listIssueNumber?: number;
  setIssueNavigation?: (navigation: IssueNavigation | undefined) => void;
  detail?: ReactNode;
  receipt: (message: IMMessage) => ReactNode;
};
export const ScionContext = createContext<ScionActions | null>(null);
export const RoomHeaderHost = createContext<HTMLElement | null>(null);
