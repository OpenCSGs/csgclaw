import type { ComponentProps } from "react";
import { Breadcrumb, DialogContent } from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import styles from "./CloudDrive.module.css";

export function DriveBreadcrumb({
  parts,
  onNavigate,
  t,
}: {
  parts: string[];
  onNavigate: (path: string) => void;
  t: TranslateFn;
}) {
  return (
    <Breadcrumb
      className={styles.path}
      aria-label={t("driveLocation")}
      overflowLabel={t("chatBreadcrumbShowEarlier")}
      dividerSrc="icons/chevron.svg"
      dividerSize={12}
      items={[t("driveAllProjects"), ...parts].map((label, index) => ({
        label,
        current: index === parts.length,
        onClick: () => onNavigate(parts.slice(0, index).join("/")),
      }))}
    />
  );
}

export function DriveDialogContent(
  props: Omit<ComponentProps<typeof DialogContent>, "className" | "overlayClassName">,
) {
  return (
    <DialogContent
      aria-describedby={undefined}
      className={styles.dialog}
      overlayClassName={styles.overlay}
      {...props}
    />
  );
}
