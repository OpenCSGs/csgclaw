import { Cloud } from "lucide-react";
import styles from "./CloudBadge.module.css";

export function CloudBadge({ label }: { label: string }) {
  return (
    <span className={styles.badge}>
      <Cloud size={10} aria-hidden="true" />
      {label}
    </span>
  );
}
