/*! Derived from CSGClaw. Modified for standalone csgclaw-ui distribution. */
import styles from "./SegmentedControl.module.css";
import { ToggleGroup } from "radix-ui";
import type { ReactNode } from "react";
import { Tooltip, type TooltipContentProps } from "../Tooltip/index.js";
import { classNames } from "../../lib/classNames.js";

export type SegmentedControlOption<Value extends string> = {
  value: Value;
  label: ReactNode;
  accessibleName?: string;
  disabled?: boolean;
};

export function SegmentedControl<Value extends string>({
  value,
  onChange,
  options,
  label,
  className,
  size = "md",
  variant = "default",
  tooltipSide,
}: {
  value: Value;
  onChange: (value: Value) => void;
  options: readonly SegmentedControlOption<Value>[];
  label: string;
  className?: string;
  size?: "sm" | "md";
  variant?: "default" | "text" | "underline" | "pill";
  tooltipSide?: TooltipContentProps["side"];
}) {
  return (
    <ToggleGroup.Root
      type="single"
      value={value}
      className={classNames(styles["csg-segmented-control"], className)}
      aria-label={label}
      data-size={size}
      data-variant={variant}
      onValueChange={(next) => {
        const option = options.find(
          (item) => item.value === next && !item.disabled,
        );
        if (option) onChange(option.value);
      }}
    >
      {options.map((option) => (
        <Tooltip
          key={option.value}
          content={option.accessibleName}
          contentProps={{ side: tooltipSide }}
        >
          <ToggleGroup.Item
            data-csg-control="segmented-control"
            value={option.value}
            disabled={option.disabled}
            className={styles["csg-segmented-control-item"]}
            aria-label={option.accessibleName}
          >
            {option.label}
          </ToggleGroup.Item>
        </Tooltip>
      ))}
    </ToggleGroup.Root>
  );
}
