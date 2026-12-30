import { AlertTriangle, CircleAlert, CircleCheck, Info } from "lucide-react";

export const noticeIcons = {
  info: Info,
  success: CircleCheck,
  warning: AlertTriangle,
  error: CircleAlert,
};

export type NoticeTone = keyof typeof noticeIcons;
